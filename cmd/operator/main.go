// Command operator serves the clan API on a network. It reads the two
// contracts, keeps a copy of their events in a SQLite file (so lists and the
// notice feed need no database), keeps the texts members publish in a
// folder, and relays the calls members sign, paying their fees with its
// own key. It cannot approve anything for a member.
//
// The fee payer's key is read from a file only the operator can read (see
// -env); it is never printed. On the test network it is a test key with no
// value.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/interlinked-project/clan/modules/client/chain"
	"github.com/interlinked-project/clan/modules/client/clan"
	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/submit"
	"github.com/interlinked-project/clan/modules/handler/api"
	"github.com/interlinked-project/clan/votes/modules/client/votes"
)

var (
	_ clan.Ledger     = (*chain.Chain)(nil)
	_ votes.Ledger    = (*chain.Chain)(nil)
	_ votes.TextStore = chain.Files{}
	_ api.Notices     = (*chain.Chain)(nil)
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8490", "where to listen")
	url := flag.String("rpc", rpc.Testnet, "the network's RPC address")
	phrase := flag.String("passphrase", submit.Testnet, "the network")
	clanID := flag.String("clan", "", "the clan contract")
	votesID := flag.String("votes", "", "the Votes contract")
	dir := flag.String("dir", "operator-data", "where the copy and texts go")
	from := flag.Int64("from", 0,
		"first ledger to read, for a new copy (0: the newest)")
	env := flag.String("env", ".env.testnet", "file with the payer's key")
	name := flag.String("payer", "infrastructure",
		"whose key pays (SESSION_<NAME>_SECRET in the file)")
	peers := flag.String("import", "",
		"operators to copy the history from, comma separated, e.g. "+
			"http://host:8490 (once, for a copy with a gap or a new operator)")
	every := flag.Duration("every", 6*time.Second, "how often to read events")
	flag.Parse()
	if err := run(*addr, *url, *phrase, *clanID, *votesID, *dir, *from,
		*env, *name, *peers, *every); err != nil {
		log.Fatal("failed: ", err)
	}
}

func run(addr, url, phrase, clanID, votesID, dir string, from int64,
	env, name, peers string, every time.Duration) error {
	if clanID == "" || votesID == "" {
		return errors.New("name the contracts with -clan and -votes")
	}
	payer, err := key(env, name)
	if err != nil {
		return err
	}
	rc := rpc.New(url)
	ctx := context.Background()
	if from == 0 {
		if from, err = rc.LatestLedger(ctx); err != nil {
			return fmt.Errorf("the network does not answer: %w", err)
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	rd := &chain.Reader{RPC: rc, Clan: clanID, Votes: votesID,
		Source: payer.Address()}
	if peers != "" {
		n, err := chain.Adopt(ctx, filepath.Join(dir, "copy.db"), clanID,
			votesID, from, strings.Split(peers, ","),
			func(ctx context.Context, c *chain.Copy) error {
				return chain.Verify(ctx, c, rd)
			})
		if err != nil {
			return fmt.Errorf("the copy was not taken: %w", err)
		}
		log.Printf("took %d events from %s, checked against the "+
			"network", n, peers)
	}
	cp, err := chain.NewCopy(filepath.Join(dir, "copy.db"), clanID,
		votesID, from)
	if err != nil {
		return err
	}
	rl := &chain.Relay{RPC: rc, Passphrase: phrase, Clan: clanID,
		Votes: votesID, Payer: payer}
	defer cp.Close()
	c := &chain.Chain{Reader: rd, Copy: cp}
	mux := http.NewServeMux()
	mux.Handle("/api/v1/copy/", http.StripPrefix("/api/v1/copy",
		chain.Share(cp)))
	h := api.New(api.Services{ClanID: clanID, VotesID: votesID, Clan: c,
		Votes: c, Texts: chain.Files{Dir: filepath.Join(dir, "texts")},
		Notices: c, Builder: rl, Relay: rl, Gate: rl})
	mux.Handle("/", h)
	go func() {
		for {
			if n, err := cp.Poll(ctx, rc); err != nil {
				if errors.Is(err, rpc.ErrTooOld) {
					log.Print("the network no longer has the events this " +
						"copy needs: start again with -import")
				} else {
					log.Print("reading events: ", err)
				}
			} else if n > 0 {
				log.Printf("took in %d events", n)
			}
			time.Sleep(every)
		}
	}()
	log.Printf("serving on http://%s, paying with %s", addr,
		payer.Address())
	return http.ListenAndServe(addr, mux)
}

func key(path, name string) (*submit.KeySigner, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("no key file %s", path)
	}
	defer f.Close()
	want := "SESSION_" + strings.ToUpper(name) + "_SECRET"
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if ok && k == want {
			s, err := submit.NewKeySigner(v)
			if err != nil {
				return nil, errors.New("the payer's key is not valid")
			}
			return s, nil
		}
	}
	return nil, fmt.Errorf("no %s in %s", want, path)
}
