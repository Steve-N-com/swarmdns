package main

import (
	"net"
	"reflect"
	"testing"

	"github.com/Steve-N-com/swarmdns/swarm"
	"github.com/miekg/dns"
)

func TestParseRequiredServices(t *testing.T) {
	tests := []struct {
		name string
		input string
		want []string
	}{
		{name: "empty", input: "", want: nil},
		{name: "single service", input: "api", want: []string{"api"}},
		{name: "trims whitespace", input: " api, cache , queue ", want: []string{"api", "cache", "queue"}},
		{name: "ignores empty entries", input: ",api,, ,cache,", want: []string{"api", "cache"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseRequiredServices(tt.input); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseRequiredServices(%q) = %#v, want %#v", tt.input, got, tt.want)
			}
		})
	}
}

func TestMatchingDomain(t *testing.T) {
	swarmDomains = arrayFlags{"example.com", "internal.test"}
	tests := []struct {
		name string
		domain string
		want *string
	}{
		{name: "base domain", domain: "example.com.", want: strPtr("example.com")},
		{name: "subdomain", domain: "api.example.com.", want: strPtr("example.com")},
		{name: "case insensitive", domain: "API.EXAMPLE.COM.", want: strPtr("example.com")},
		{name: "another configured domain", domain: "db.internal.test.", want: strPtr("internal.test")},
		{name: "unrelated suffix", domain: "notexample.com.", want: nil},
		{name: "unconfigured domain", domain: "example.org.", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := matchingDomain(tt.domain)
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Fatalf("matchingDomain(%q) = %v, want %v", tt.domain, got, tt.want)
			}
		})
	}
}

func strPtr(value string) *string { return &value }

func TestManagerNodesOnly(t *testing.T) {
	input := []swarm.SwarmNode{
		{Ip: "10.0.0.1", IsManager: true},
		{Ip: "10.0.0.2", IsManager: false},
		{Ip: "10.0.0.3", IsManager: true},
	}
	want := []swarm.SwarmNode{input[0], input[2]}
	if got := managerNodesOnly(input); !reflect.DeepEqual(got, want) {
		t.Fatalf("managerNodesOnly() = %#v, want %#v", got, want)
	}
	if got := managerNodesOnly(nil); len(got) != 0 {
		t.Fatalf("managerNodesOnly(nil) = %#v, want no nodes", got)
	}
}

func TestSelectNodesForService(t *testing.T) {
	managers := []swarm.SwarmNode{{Ip: "10.0.0.1", IsManager: true}}
	workers := []swarm.SwarmNode{{Ip: "10.0.0.2"}}
	defaults := append(append([]swarm.SwarmNode{}, managers...), workers...)

	tests := []struct {
		name string
		mapping localServiceMapping
		serviceNodes []swarm.SwarmNode
		includeWorkers bool
		want []swarm.SwarmNode
	}{
		{name: "service nodes take precedence", mapping: localServiceMapping{Service: "api"}, serviceNodes: workers, want: workers},
		{name: "manager-only mapping filters service nodes", mapping: localServiceMapping{Service: "api", ManagerOnly: true}, serviceNodes: defaults, want: managers},
		{name: "manager-only falls back to default managers", mapping: localServiceMapping{Service: "api", ManagerOnly: true}, want: managers},
		{name: "empty service falls back to all nodes when workers enabled", mapping: localServiceMapping{Service: "api"}, includeWorkers: true, want: defaults},
		{name: "empty service falls back to managers by default", mapping: localServiceMapping{Service: "api"}, want: managers},
		{name: "manager-only fallback honors worker policy", mapping: localServiceMapping{Service: "api", ManagerOnly: true}, includeWorkers: true, want: defaults},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := selectNodesForService(tt.mapping, defaults, tt.serviceNodes, tt.includeWorkers)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("selectNodesForService() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestLocalServiceForDomain(t *testing.T) {
	localServices = map[string]localServiceMapping{
		"api": {Service: "api-service", ManagerOnly: true},
	}
	tests := []struct {
		name string
		domain string
		base string
		want localServiceMapping
		ok bool
	}{
		{name: "mapped subdomain", domain: "api.example.com.", base: "example.com", want: localServices["api"], ok: true},
		{name: "case insensitive", domain: "API.EXAMPLE.COM.", base: "EXAMPLE.COM.", want: localServices["api"], ok: true},
		{name: "unmapped prefix", domain: "web.example.com.", base: "example.com", ok: false},
		{name: "base domain is not a service", domain: "example.com.", base: "example.com", ok: false},
		{name: "wrong base domain", domain: "api.example.org.", base: "example.com", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := localServiceForDomain(tt.domain, tt.base)
			if ok != tt.ok || (ok && !reflect.DeepEqual(got, tt.want)) {
				t.Fatalf("localServiceForDomain(%q, %q) = (%#v, %v), want (%#v, %v)", tt.domain, tt.base, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestAnswerForNodes(t *testing.T) {
	nodes := []swarm.SwarmNode{
		{Ip: "10.0.0.1", IsManager: true},
		{Ip: "10.0.0.2", IsManager: false},
	}
	tests := []struct {
		name string
		includeWorkers bool
		want []string
	}{
		{name: "manager nodes only", want: []string{"10.0.0.1"}},
		{name: "includes workers", includeWorkers: true, want: []string{"10.0.0.1", "10.0.0.2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			records := answerForNodes("api.example.com.", nodes, tt.includeWorkers)
			if len(records) != len(tt.want) {
				t.Fatalf("answerForNodes() returned %d records, want %d", len(records), len(tt.want))
			}
			got := make([]string, 0, len(records))
			for _, record := range records {
				a, ok := record.(*dns.A)
				if !ok {
					t.Fatalf("answer record has type %T, want *dns.A", record)
				}
				if a.Hdr.Name != "api.example.com." || a.Hdr.Rrtype != dns.TypeA || a.Hdr.Class != dns.ClassINET || a.Hdr.Ttl != uint32(TTL) {
					t.Errorf("unexpected DNS header: %#v", a.Hdr)
				}
				if a.A.To4() == nil {
					t.Errorf("record contains invalid IPv4 address %v", a.A)
				}
				got = append(got, a.A.String())
			}
			if !sameStrings(got, tt.want) {
				t.Fatalf("answerForNodes() addresses = %v, want %v", got, tt.want)
			}
		})
	}
	if got := answerForNodes("api.example.com.", nil, true); len(got) != 0 {
		t.Fatalf("answerForNodes() with no nodes returned %v, want none", got)
	}
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) { return false }
	counts := make(map[string]int, len(a))
	for _, value := range a { counts[value]++ }
	for _, value := range b {
		if counts[value] == 0 { return false }
		counts[value]--
	}
	return true
}

func TestShuffleRRsDoesNotLoseRecords(t *testing.T) {
	input := []dns.RR{
		&dns.A{Hdr: dns.RR_Header{Name: "a.example.", Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.ParseIP("10.0.0.1")},
		&dns.A{Hdr: dns.RR_Header{Name: "b.example.", Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.ParseIP("10.0.0.2")},
	}
	got := shuffleRRs(input)
	if len(got) != len(input) {
		t.Fatalf("shuffleRRs() returned %d records, want %d", len(got), len(input))
	}
	if !reflect.DeepEqual(input, got) && !reflect.DeepEqual(got, input) {
		// Compare record identity by content; order is intentionally unspecified.
		for _, want := range input {
			found := false
			for _, actual := range got {
				if reflect.DeepEqual(want, actual) { found = true; break }
			}
			if !found { t.Errorf("shuffleRRs() lost record %v", want) }
		}
	}
}
