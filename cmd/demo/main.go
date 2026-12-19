// Command demo serves the clan API on this computer with a clan in memory,
// so a page can be built and tried without a network. It is a stand-in for
// an operator: nothing here touches a ledger, and it checks no signatures.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"strconv"
	"sync"

	"github.com/interlinked-project/clan/modules/fake"
	"github.com/interlinked-project/clan/modules/handler/api"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8480", "where to listen")
	flag.Parse()

	var (
		mu      sync.Mutex
		chain   *fake.Chain
		secrets []fake.Secret
		current http.Handler
	)
	reset := func() {
		mu.Lock()
		defer mu.Unlock()
		chain, secrets = fake.Demo()
		// no Prove: the demo takes the account in `Authorization: Demo
		// <account>` as claimed, like the rest of it checks no signature
		current = api.New(api.Services{
			Operator: fake.DemoOperator(),
			Hub: api.Fixed{{
				ClanID: fake.DemoClan, VotesID: fake.DemoVotes,
				Clan: chain, Votes: chain, Texts: chain, Entry: chain,
				Notices: chain, Relay: chain, Access: &api.Access{},
			}},
		})
	}
	reset()

	mux := http.NewServeMux()
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		h := current
		mu.Unlock()
		h.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /demo", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		accounts := []string{}
		for i := byte(1); i <= 5; i++ {
			accounts = append(accounts, fake.Address(i))
		}
		reply(w, map[string]any{
			"clan": fake.DemoClan, "votes": fake.DemoVotes,
			"now": chain.Now(), "accounts": accounts, "secrets": secrets,
			"note": "accounts 1-3 are members, 4 is invited, 5 is a stranger",
		})
	})
	mux.HandleFunc("POST /demo/advance", func(
		w http.ResponseWriter, r *http.Request,
	) {
		secs, _ := strconv.ParseInt(r.URL.Query().Get("seconds"), 10, 64)
		mu.Lock()
		chain.Advance(secs)
		now := chain.Now()
		mu.Unlock()
		reply(w, map[string]int64{"now": now})
	})
	mux.HandleFunc("POST /demo/reset", func(
		w http.ResponseWriter, r *http.Request,
	) {
		reset()
		reply(w, map[string]string{"reset": "ok"})
	})
	log.Printf("clan demo on http://%s (accounts: GET /demo)", *addr)
	log.Fatal(http.ListenAndServe(*addr, cors(mux)))
}

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
		if r.Method == http.MethodOptions {
			return
		}
		next.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
