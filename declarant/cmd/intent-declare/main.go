// intent-declare declares one intent against a running gate through the
// declarant SDK (CONTRACT.md §2.7): derive-or-take an idempotency key, POST
// the exact §2.2 wire shape, classify the terminal, and say what a caller
// may do next.
//
//	intent-declare -gate http://127.0.0.1:8080 -seed run-42 -spec-hash <hex> \
//	    (-key K [-scope per-actor] | -scope per-actor -run R -tool T -args '<canonical-json>') \
//	    [-rule-hash H] [-action-digest D]
//
// -action-digest is the SHA-256 of the action's bytes, 64 lowercase hex digits.
// The gate takes it only where the key ends in ':' and the same digits, as a
// derived key does when -args is those bytes, and writes it into the grant.
//
// Prints one line:
//
//	class=<CLASS> terminal=<T> reason=<R> same_key_retry_safe=<bool> read_back=<bool>
//
// read_back is true where the class was not answered to this call but read from
// the feed after it (the 500 edge, §2.7). The exit says what a script may do:
//
//	0  PROCEED, answered to this call: the action may run
//	1  anything else: refused, a 400, not decided, or not known here
//	2  wrong usage (-h included), or no answer to the declaration that can be read
//	3  SHADOW_RECORDED, answered or read back: nothing was authorized
//	4  PROCEED, read back: the action was authorized once, and may already have run
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/hossainpazooki/intent-plane/declarant"
)

func main() {
	gate := flag.String("gate", "", "gate origin, e.g. http://127.0.0.1:8080")
	seed := flag.String("seed", "", "episode seed (drives the deterministic intent id)")
	specHash := flag.String("spec-hash", "", "content address of the attested spec payload")
	scope := flag.String("scope", "", "idempotency scope (carried data; folded into a derived key)")
	key := flag.String("key", "", "explicit idempotency key (mutually exclusive with -run/-tool/-args)")
	run := flag.String("run", "", "agent run id (key derivation)")
	tool := flag.String("tool", "", "tool name (key derivation)")
	args := flag.String("args", "", "canonical action args (key derivation; caller-canonicalized bytes)")
	ruleHash := flag.String("rule-hash", "", "optional rule artifact hash passthrough")
	actionDigest := flag.String("action-digest", "", "optional SHA-256 of the action's bytes, 64 lowercase hex; the key has to end in it")
	// ContinueOnError: by default the package exits 0 on -h, and 0 is a grant here.
	flag.CommandLine.Init("intent-declare", flag.ContinueOnError)
	if err := flag.CommandLine.Parse(os.Args[1:]); err != nil {
		os.Exit(2) // the package has said why
	}
	if flag.NArg() > 0 { // parsing stops there, so the flags after it would be dropped
		fmt.Fprintf(os.Stderr, "intent-declare: %q is not a flag or its value, and the flags after it would be dropped\n", flag.Arg(0))
		os.Exit(2)
	}
	if *gate == "" || *seed == "" || *specHash == "" {
		fmt.Fprintln(os.Stderr, "usage: intent-declare -gate URL -seed S -spec-hash H (-key K [-scope SC] | -scope SC -run R -tool T -args A)")
		os.Exit(2)
	}
	given := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["action-digest"] && *actionDigest == "" { // the grant would not name the action
		fmt.Fprintln(os.Stderr, "intent-declare: -action-digest is given and empty")
		os.Exit(2)
	}
	k := *key
	if k == "" {
		// A -scope or -args left out would make another key for the same action.
		// Until 2026-12-28 it was taken as empty, so an empty one keeps that key.
		if *run == "" || *tool == "" || !given["scope"] || !given["args"] {
			fmt.Fprintln(os.Stderr, "intent-declare: need -key, or all of -scope, -run, -tool and -args to derive one\n"+
				"(an action declared before without -scope or -args keeps its key with an empty one: -scope= or -args=)")
			os.Exit(2)
		}
		k = declarant.DeriveKey(*scope, *run, *tool, []byte(*args))
	}

	c := &declarant.Client{BaseURL: *gate}
	res, err := c.Declare(context.Background(), declarant.Request{
		EpisodeSeed:      *seed,
		IdempotencyKey:   k,
		RuleArtifactHash: *ruleHash,
		ActionDigest:     *actionDigest,
		IntentSpecHash:   *specHash,
		IdempotencyScope: *scope,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "intent-declare: %v\n", err)
		os.Exit(2)
	}
	terminal, reason := "", ""
	if res.Terminal != nil {
		terminal, reason = res.Terminal.Terminal, res.Terminal.Reason
	}
	readBack := res.FeedConsulted && res.Class != declarant.Indeterminate
	fmt.Printf("class=%s terminal=%s reason=%s same_key_retry_safe=%v read_back=%v\n", res.Class, terminal, reason, res.SameKeyRetrySafe, readBack)
	switch {
	case res.Class == declarant.Proceed && !readBack:
		os.Exit(0)
	case res.Class == declarant.Proceed:
		os.Exit(4)
	case res.Class == declarant.ShadowRecorded:
		os.Exit(3)
	}
	os.Exit(1)
}
