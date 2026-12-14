package main

import (
	_ "embed"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Steve-N-com/swarmdns/swarm"
	"github.com/miekg/dns"
)

//go:embed VERSION
var version string

type arrayFlags []string
func (i *arrayFlags) String() string { return "my string representation" }
func (i *arrayFlags) Set(value string) error { *i = append(*i, value); return nil }

const NodeRefreshInterval = 60
const TTL = NodeRefreshInterval

var logger *log.Logger
var client swarm.Client
var logflag bool
var rateLimit int64
var nodes []swarm.SwarmNode
var mutex = &sync.Mutex{}
var swarmDomains arrayFlags
type localServiceMapping struct {
	Service     string
	ManagerOnly bool
}

var localServices map[string]localServiceMapping
var environmentLocalServices map[string]localServiceMapping
var nodesByService map[string][]swarm.SwarmNode

func main() {
	log.Printf("SwarmDNS %s", strings.TrimSpace(version))

	var err error
	var handler dns.HandlerFunc
	flag.Var(&swarmDomains, "domain", "[required] Domain to resolve addresses for (can be specified multiple times)")
	flag.BoolVar(&logflag, "log", false, "Log requests to stdout")
	flag.Int64Var(&rateLimit, "rate-limit", 0, "Number of simultaneous requests being worked on")
	flag.Parse()
	if len(swarmDomains) == 0 {
		flag.Usage()
		fmt.Fprintf(os.Stderr, "No domains given. Aborting.")
		os.Exit(1)
	}
	logger = log.New(os.Stderr, "", 0)
	logger.Printf("Using domains: %v", swarmDomains)
	environmentLocalServices = parseLocalServices(os.Getenv("SWARMDNS_LOCAL_SERVICES"))
	localServices = environmentLocalServices
	nodesByService = make(map[string][]swarm.SwarmNode)
	if rateLimit > 0 { logger.Printf("Limiting the number of simultaneous requests to %d", rateLimit) }
	client, err = swarm.NewClient()
	if err != nil { panic(err) }
	refreshNodes()
	ticker := time.NewTicker(time.Second * NodeRefreshInterval)
	go func() { for range ticker.C { refreshNodes() } }()
	if rateLimit > 0 {
		limit := make(chan struct{}, rateLimit)
		handler = dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
			limit <- struct{}{}
			defer func() { <-limit }()
			handleRequest(w, r)
		})
	} else { handler = dns.HandlerFunc(handleRequest) }
	go func() {
		srv := &dns.Server{Addr: ":53", Net: "udp", Handler: handler}
		if err := srv.ListenAndServe(); err != nil { logger.Fatalf("Failed to set udp listener %s\\n", err.Error()) }
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	for {
		select {
		case received := <-sig:
			logger.Fatalf("Signal (%d) received, stopping\\n", received)
			ticker.Stop()
		}
	}
}

func matchingDomain(domain string) *string {
	normalizedDomain := strings.ToLower(domain)
	for _, name := range swarmDomains {
		if normalizedDomain == name+"." || strings.HasSuffix(normalizedDomain, "."+name+".") { return &name }
	}
	return nil
}

func handleRequest(w dns.ResponseWriter, r *dns.Msg) {
	m := new(dns.Msg)
	m.SetReply(r)
	m.Authoritative = true
	if len(r.Question) == 0 { w.WriteMsg(m); return }
	domain := r.Question[0].Name
	swarmDomain := matchingDomain(domain)
	if swarmDomain != nil && r.Question[0].Qtype == dns.TypeA {
		if logflag {
			ip, _, _ := net.SplitHostPort(w.RemoteAddr().String())
			logger.Printf("Request: %15s %s", ip, domain)
		}
		mutex.Lock()
		mapping, mapped := localServiceForDomain(domain, *swarmDomain)
		selectedNodes := nodes
		includeWorkers := false
		if mapped {
			serviceNodes := nodesByService[mapping.Service]
			if mapping.ManagerOnly {
				var managerNodes []swarm.SwarmNode
				for _, node := range serviceNodes {
					if node.IsManager {
						managerNodes = append(managerNodes, node)
					}
				}
				// Use the mapping only when the service has an active manager task.
				// Otherwise retain the default manager-node response.
				if len(managerNodes) > 0 {
					selectedNodes = managerNodes
				}
			} else if len(serviceNodes) > 0 {
				// An inactive service must not produce an empty DNS response.
				// Keep the default manager-node response until the service is running.
				selectedNodes = serviceNodes
				includeWorkers = true
			}
		}
		selectedNodes = append([]swarm.SwarmNode(nil), selectedNodes...)
		mutex.Unlock()
		m.Answer = answerForNodes(domain, selectedNodes, includeWorkers)
	} else { m.Answer = []dns.RR{} }
	_ = w.WriteMsg(m)
}

func answerForNodes(domain string, selectedNodes []swarm.SwarmNode, includeWorkers bool) []dns.RR {
	var records []dns.RR
	for _, node := range selectedNodes {
		if includeWorkers || node.IsManager {
			rr := new(dns.A)
			rr.Hdr = dns.RR_Header{Name: domain, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: uint32(TTL)}
			rr.A = net.ParseIP(node.Ip)
			records = append(records, rr)
		}
	}
	return shuffleRRs(records)
}

func shuffleRRs(src []dns.RR) []dns.RR {
	dest := make([]dns.RR, len(src))
	perm := rand.Perm(len(src))
	for i, v := range perm { dest[v] = src[i] }
	return dest
}

func refreshNodes() {
	refreshedNodes, err := client.ListActiveNodes()
	if err != nil { panic(err) }

	refreshedLocalServices := make(map[string]localServiceMapping, len(environmentLocalServices))
	for prefix, mapping := range environmentLocalServices {
		refreshedLocalServices[prefix] = mapping
	}
	labelMappings, err := client.ListLocalServiceMappings()
	if err != nil { panic(err) }
	for _, mapping := range labelMappings {
		refreshedLocalServices[mapping.Prefix] = localServiceMapping{
			Service: mapping.Service,
			ManagerOnly: mapping.ManagerOnly,
		}
	}

	refreshedByService := make(map[string][]swarm.SwarmNode)
	for _, mapping := range refreshedLocalServices {
		service := mapping.Service
		if _, exists := refreshedByService[service]; exists { continue }
		serviceNodes, serviceErr := client.ListActiveNodes(service)
		if serviceErr != nil { panic(serviceErr) }
		refreshedByService[service] = serviceNodes
		loggedServiceNodes := serviceNodes
		if mapping.ManagerOnly {
			var managerNodes []swarm.SwarmNode
			for _, node := range serviceNodes {
				if node.IsManager {
					managerNodes = append(managerNodes, node)
				}
			}
			// Manager-only services use active manager tasks when available.
			// If the service only runs on workers, DNS falls back to all managers.
			if len(managerNodes) > 0 {
				loggedServiceNodes = managerNodes
			} else {
				loggedServiceNodes = refreshedNodes
			}
		}
		logger.Printf("Refreshed nodes for service %q: %v", service, loggedServiceNodes)
	}
	mutex.Lock()
	localServices = refreshedLocalServices
	nodes = refreshedNodes
	nodesByService = refreshedByService
	logger.Printf("Refreshed nodes: %v", nodes)
	mutex.Unlock()
}

func parseLocalServices(value string) map[string]localServiceMapping {
	result := make(map[string]localServiceMapping)
	for _, entry := range strings.Split(value, ",") {
		parts := strings.SplitN(strings.TrimSpace(entry), "=", 2)
		if len(parts) != 2 { continue }
		prefix := strings.ToLower(strings.TrimSpace(parts[0]))
		serviceAndFlag := strings.SplitN(strings.TrimSpace(parts[1]), ":", 2)
		service := strings.TrimSpace(serviceAndFlag[0])
		managerOnly := len(serviceAndFlag) == 2 && strings.EqualFold(strings.TrimSpace(serviceAndFlag[1]), "manager")
		if prefix != "" && service != "" {
			result[prefix] = localServiceMapping{Service: service, ManagerOnly: managerOnly}
		}
	}
	return result
}

func localServiceForDomain(domain, baseDomain string) (localServiceMapping, bool) {
	name := strings.TrimSuffix(strings.ToLower(domain), ".")
	base := strings.TrimSuffix(strings.ToLower(baseDomain), ".")
	if !strings.HasSuffix(name, "."+base) { return localServiceMapping{}, false }
	prefix := strings.TrimSuffix(name, "."+base)
	mapping, ok := localServices[prefix]
	return mapping, ok
}
