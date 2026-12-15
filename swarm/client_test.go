package swarm

import (
	"reflect"
	"testing"
)

func TestParseRequiredServices(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{name: "empty", input: "", want: nil},
		{name: "single", input: "database", want: []string{"database"}},
		{name: "multiple with whitespace", input: " database, cache ,queue ", want: []string{"database", "cache", "queue"}},
		{name: "empty entries are ignored", input: "database,, ,cache,", want: []string{"database", "cache"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := parseRequiredServices(test.input); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("parseRequiredServices(%q) = %#v, want %#v", test.input, got, test.want)
			}
		})
	}
}
