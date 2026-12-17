// Command testkeys makes the three test accounts for the sessions that join
// the first clan on testnet: business, applications and infrastructure.
// The keys go to a local file that git ignores, and only the public
// addresses are printed. They are TEST keys with no value; the owner's own
// accounts never come here. A file that exists is never overwritten.
package main

import (
	"fmt"
	"os"

	"github.com/stellar/go/keypair"
)

const file = ".env.testnet"

var names = []string{"BUSINESS", "APPLICATIONS", "INFRASTRUCTURE"}

func main() {
	if _, err := os.Stat(file); err == nil {
		fmt.Println(file, "exists; keeping it. Public addresses:")
		show()
		return
	}
	body := "# Test keys for the first clan on testnet. No value. " +
		"Not committed.\n"
	for _, n := range names {
		kp, err := keypair.Random()
		if err != nil {
			fmt.Fprintln(os.Stderr, "no key:", err)
			os.Exit(1)
		}
		body += fmt.Sprintf("SESSION_%s_SECRET=%s\n", n, kp.Seed())
	}
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "not written:", err)
		os.Exit(1)
	}
	fmt.Println("written to", file, ". Public addresses:")
	show()
}

// show prints the public address of each key, never the key.
func show() {
	raw, err := os.ReadFile(file)
	if err != nil {
		return
	}
	for _, n := range names {
		prefix := "SESSION_" + n + "_SECRET="
		for _, line := range splitLines(string(raw)) {
			if len(line) > len(prefix) && line[:len(prefix)] == prefix {
				kp, err := keypair.ParseFull(line[len(prefix):])
				if err != nil {
					fmt.Println(n, "key is not valid")
					continue
				}
				fmt.Println(n, kp.Address())
			}
		}
	}
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			line := s[start:i]
			if n := len(line); n > 0 && line[n-1] == '\r' {
				line = line[:n-1]
			}
			out = append(out, line)
			start = i + 1
		}
	}
	return append(out, s[start:])
}
