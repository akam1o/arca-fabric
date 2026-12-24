package ctrlurl

import "strings"

// Parse splits a comma-separated controller URL list and trims whitespace and
// trailing slashes. Empty entries are ignored.
func Parse(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		u := strings.TrimRight(strings.TrimSpace(part), "/")
		if u != "" {
			out = append(out, u)
		}
	}
	return out
}
