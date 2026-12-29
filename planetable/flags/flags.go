// Package flags reads the arguments of the plane table's commands.
package flags

import (
	"fmt"
	"slices"
	"strings"
)

// Pair pairs a command's arguments with their values. The command takes the
// required names, all of them, and the optional ones, each once and with a
// value. An argument it does not know, cannot pair or finds twice, one with a
// blank value and a required one that is missing are errors, so that a slip of
// the hand does not do something else than what was asked for.
func Pair(args, required, optional []string) (map[string]string, error) {
	known := slices.Concat(required, optional)
	a := map[string]string{}
	for i := 0; i < len(args); i += 2 {
		flag := args[i]
		if !slices.Contains(known, flag) {
			return nil, fmt.Errorf("unknown argument %+q: want %s, each with a value", flag, strings.Join(known, ", "))
		}
		if i+1 == len(args) || slices.Contains(known, args[i+1]) {
			return nil, fmt.Errorf("%s has no value", flag)
		}
		if _, given := a[flag]; given {
			return nil, fmt.Errorf("%s is given twice", flag)
		}
		a[flag] = args[i+1]
	}
	for i, name := range known {
		if value, given := a[name]; strings.TrimSpace(value) == "" && (given || i < len(required)) {
			return nil, fmt.Errorf("%s is missing", name)
		}
	}
	return a, nil
}
