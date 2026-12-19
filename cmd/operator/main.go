// Command operator serves the clan API on a network, for every clan named
// with -clan. For each it reads the clan and its Votes contract, keeps a
// copy of their events in a SQLite file (so lists and the notice feed need
// no database), reads the texts from Store, the storage block, and relays
// the calls members sign, paying their fees with its own key. It cannot
// approve anything for a member, and it writes no text.
//
// The fee payer's key is read from a file only the operator can read (see
// -env); it is never printed. On the test network it is a test key with no
// value.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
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
	client "github.com/interlinked-project/storage/modules/client/storage"
)

var (
	_ clan.Ledger  = (*chain.Chain)(nil)
	_ votes.Ledger = (*chain.Chain)(nil)
	_ votes.Text   = chain.Store{}
	_ api.Notices  = (*chain.Chain)(nil)
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8490", "where to listen")
	url := flag.String("rpc", rpc.Testnet, "the network's RPC address")
	phrase := flag.String("passphrase", submit.Testnet, "the network")
	clans := flag.String("clan", "",
		"the clan contracts to serve, comma separated; each one's Votes "+
			"contract is read from it")
	dir := flag.String("dir", "operator-data",
		"where the copies go: one folder for each clan")
	from := flag.Int64("from", 0,
		"first ledger to read, for a new copy (0: the newest)")
	env := flag.String("env", ".env.testnet", "file with the payer's key")
	name := flag.String("payer", "infrastructure",
		"whose key pays (SESSION_<NAME>_SECRET in the file)")
	peers := flag.String("import", "",
		"operators to copy the history from, comma separated, e.g. "+
			"http://host:8490 (once, for a copy with a gap or a new operator)")
	stores := flag.String("store", "",
		"Store copies that hold the texts, comma separated (read only)")
	every := flag.Duration("every", 6*time.Second, "how often to read events")
	flag.Parse()
	if err := run(*addr, *url, *phrase, *clans, *dir, *from,
		*env, *name, *peers, *stores, *every); err != nil {
		log.Fatal("failed: ", err)
	}
}

func run(addr, url, phrase, clans, dir string, from int64,
	env, name, peers, stores string, every time.Duration) error {
	if clans == "" {
		return errors.New("name the clan contracts with -clan")
	}
	if stores == "" {
		return errors.New("name the Store copies with -store")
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
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return err
	}
	texts := chain.Store{Copies: client.Replicas{
		URLs: strings.Split(stores, ",")}}
	var served api.Fixed
	for _, id := range strings.Split(clans, ",") {
		s, err := serve(ctx, rc, payer, phrase, id, filepath.Join(dir, id),
			from, peers, every, secret, texts)
		if err != nil {
			return fmt.Errorf("clan %s: %w", id, err)
		}
		served = append(served, s)
	}
	h := api.New(api.Services{Operator: payer.Address(), Hub: served})
	log.Printf("serving %d clan(s) on http://%s, paying with %s",
		len(served), addr, payer.Address())
	return http.ListenAndServe(addr, h)
}

// serve opens one clan: its Votes contract (from the clan), its copy of
// the events (kept up to date in the background) and what the API needs.
func serve(ctx context.Context, rc *rpc.Client, payer *submit.KeySigner,
	phrase, clanID, dir string, from int64, peers string,
	every time.Duration, secret []byte, texts chain.Store,
) (*api.Served, error) {
	rd := &chain.Reader{RPC: rc, Clan: clanID, Source: payer.Address()}
	in, err := rd.Info(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot read the clan: %w", err)
	}
	if in.Votes == "" {
		return nil, errors.New("the clan is not bound to a Votes contract")
	}
	rd.Votes = in.Votes
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if rec, ok, err := rd.Entry(ctx); err != nil {
		log.Printf("clan %s: cannot read its entry: %v", clanID, err)
	} else if !ok || !rec.Names(payer.Address()) {
		log.Printf("clan %s: its entry does not name this operator yet; "+
			"it is served by its id and not listed", clanID)
	}
	path := filepath.Join(dir, "copy.db")
	if peers != "" {
		var bases []string
		for _, p := range strings.Split(peers, ",") {
			bases = append(bases, p+"/api/v1/clan/"+clanID)
		}
		n, err := chain.Adopt(ctx, path, clanID, in.Votes, from, bases,
			func(ctx context.Context, c *chain.Copy) error {
				return chain.Verify(ctx, c, rd)
			})
		if err != nil {
			return nil, fmt.Errorf("the copy was not taken: %w", err)
		}
		log.Printf("clan %s: took %d events from %s, checked against the "+
			"network", clanID, n, peers)
	}
	cp, err := chain.NewCopy(path, clanID, in.Votes, from)
	if err != nil {
		return nil, err
	}
	rl := &chain.Relay{RPC: rc, Passphrase: phrase, Clan: clanID,
		Votes: in.Votes, Payer: payer}
	c := &chain.Chain{Reader: rd, Copy: cp}
	go func() {
		for {
			if n, err := cp.Poll(ctx, rc); err != nil {
				if errors.Is(err, rpc.ErrTooOld) {
					log.Printf("clan %s: the network no longer has the "+
						"events this copy needs: start again with -import",
						clanID)
				} else {
					log.Printf("clan %s: reading events: %v", clanID, err)
				}
			} else if n > 0 {
				log.Printf("clan %s: took in %d events", clanID, n)
			}
			time.Sleep(every)
		}
	}()
	return &api.Served{ClanID: clanID, VotesID: in.Votes, Clan: c, Votes: c,
		Texts: texts, Entry: rd, Notices: c, Builder: rl, Relay: rl,
		Access: &api.Access{Secret: secret, Prove: rl},
		Copy:   chain.Share(cp)}, nil
}

func key(path, name string) (*submit.KeySigner, error) {
	want := "SESSION_" + strings.ToUpper(name) + "_SECRET"
	v, err := variable(path, want)
	if err != nil {
		return nil, err
	}
	s, err := submit.NewKeySigner(v)
	if err != nil {
		return nil, errors.New("the payer's key is not valid")
	}
	return s, nil
}

// variable reads NAME=value from a file only the operator can read.
func variable(path, want string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("no key file %s", path)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if ok && k == want {
			return v, nil
		}
	}
	return "", fmt.Errorf("no %s in %s", want, path)
}
