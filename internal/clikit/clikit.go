// Package clikit holds the small flag/stdin helpers shared by the dzb and
// dev command-line entrypoints.
package clikit

import (
	"flag"
	"fmt"
	"os"
	"strings"
)

// NewFlagSet builds a flag set that reports parse errors on stderr.
func NewFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

// MultiFlag collects repeated string flags into a slice.
type MultiFlag []string

func (m *MultiFlag) String() string { return strings.Join(*m, ",") }

func (m *MultiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

// CommaList is a repeatable flag whose values may also be comma-separated
// lists: "--x a,b --x c" yields [a b c].
type CommaList []string

func (l *CommaList) String() string { return strings.Join(*l, ",") }

func (l *CommaList) Set(v string) error {
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			*l = append(*l, item)
		}
	}
	return nil
}

// ParseKeyValues turns "key=value" items into a map, rejecting empty or
// malformed entries.
func ParseKeyValues(items []string) (map[string]string, error) {
	out := map[string]string{}
	for _, item := range items {
		k, v, ok := strings.Cut(item, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("invalid key=value %q", item)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, nil
}
