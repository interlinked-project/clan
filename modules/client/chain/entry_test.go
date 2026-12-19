package chain

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/interlinked-project/clan/modules/client/entry"
	"github.com/interlinked-project/clan/modules/client/rpc"
	"github.com/interlinked-project/clan/modules/client/scv"
	"github.com/stellar/go/xdr"
)

// cmsNet answers the views of a clan and of the CMS contract it names.
func cmsNet(
	t *testing.T, clanID, cms, op string, cfg map[string]string, named bool,
) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		var req struct {
			Params struct {
				Transaction string `json:"transaction"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		var env xdr.TransactionEnvelope
		if err := xdr.SafeUnmarshalBase64(
			req.Params.Transaction, &env); err != nil {
			t.Error(err)
		}
		inv := env.Operations()[0].Body.InvokeHostFunctionOp.
			HostFunction.InvokeContract
		fn := string(inv.FunctionName)
		var answer xdr.ScVal
		switch {
		case fn == "entry" && named:
			answer = addr(t, cms)
		case fn == "entry":
			answer = scv.Void()
		case fn == "votes":
			answer = addr(t, contract(2))
		case fn == "operators":
			answer = scv.Vec(scv.Map(map[string]xdr.ScVal{
				"operator": addr(t, op), "locked_keys": scv.Vec()}))
		case fn == "get_config":
			key := string(*inv.Args[0].Str)
			v, ok := cfg[key]
			if !ok {
				// a key not set is a contract error
				out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0",
					"id": 1, "result": map[string]any{
						"error": "HostError: Error(Contract, #3)"}})
				_, _ = w.Write(out)
				return
			}
			answer = scv.Vec(scv.Sym("Text"), scv.Map(map[string]xdr.ScVal{
				"value": scv.Str(v)}))
		default:
			t.Errorf("unexpected view %s", fn)
		}
		res := map[string]any{"results": []any{map[string]string{
			"xdr": b64(t, answer)}}, "latestLedger": 5}
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
			"result": res})
		_, _ = w.Write(out)
	}))
}

func TestTheEntryIsReadThroughTheClansPointerFromTheCMS(t *testing.T) {
	clanID, cms, a := contract(1), contract(3), account(t)
	srv := cmsNet(t, clanID, cms, a, map[string]string{
		entry.OperatorURL + a: "https://op.example",
		entry.Name:            "First clan", entry.Info: "ab",
		entry.Listed: "true"}, true)
	defer srv.Close()
	r := &Reader{RPC: rpc.New(srv.URL), Clan: clanID, Votes: contract(2),
		Source: a}
	rec, ok, err := r.Entry(context.Background())
	if err != nil || !ok {
		t.Fatalf("%v %v", ok, err)
	}
	if rec.CMS != cms || rec.Votes != contract(2) ||
		rec.Name != "First clan" || rec.Info != "ab" || !rec.Listed ||
		len(rec.Operators) != 1 ||
		rec.Operators[0].URL != "https://op.example" ||
		!rec.Names(a) || rec.Names("G"+strings.Repeat("A", 55)) {
		t.Fatalf("%+v", rec)
	}
}

func TestAnUnsetKeyIsNotAnError(t *testing.T) {
	clanID, cms, a := contract(1), contract(3), account(t)
	srv := cmsNet(t, clanID, cms, a, nil, true)
	defer srv.Close()
	r := &Reader{RPC: rpc.New(srv.URL), Clan: clanID, Source: a}
	rec, ok, err := r.Entry(context.Background())
	if err != nil || !ok || rec.Listed || rec.Operators[0].URL != "" {
		t.Fatalf("%+v %v %v", rec, ok, err)
	}
}

func TestAClanWithNoEntryHasNoRecord(t *testing.T) {
	clanID, a := contract(1), account(t)
	srv := cmsNet(t, clanID, contract(3), a, nil, false)
	defer srv.Close()
	r := &Reader{RPC: rpc.New(srv.URL), Clan: clanID, Source: a}
	if _, ok, err := r.Entry(context.Background()); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
}
