// Package rpc is a small client of a Soroban RPC server: the calls the
// clan needs to read the ledger and to send a signed transaction. It holds
// no keys and no state.
package rpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Testnet is the public test network's RPC address.
const Testnet = "https://soroban-testnet.stellar.org"

// Client talks JSON-RPC to one server.
type Client struct {
	URL  string
	HTTP *http.Client
}

// New makes a client with a timeout, so a slow server cannot hang a caller.
func New(url string) *Client {
	return &Client{URL: url, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

type request struct {
	Version string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type response struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Call sends one request and reads the result into out (nil to ignore it).
func (c *Client) Call(
	ctx context.Context, method string, params, out any,
) error {
	body, err := json.Marshal(request{"2.0", 1, method, params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(
		ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return err
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("rpc %s: status %d", method, res.StatusCode)
	}
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("rpc %s: %w", method, err)
	}
	if r.Error != nil {
		return fmt.Errorf("rpc %s: %s (%d)", method, r.Error.Message,
			r.Error.Code)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(r.Result, out)
}

// Event is one contract event as the server gives it. Topic and Value are
// base64 XDR.
type Event struct {
	ID           string   `json:"id"`
	Ledger       int64    `json:"ledger"`
	ContractID   string   `json:"contractId"`
	PagingToken  string   `json:"pagingToken"`
	Topic        []string `json:"topic"`
	Value        string   `json:"value"`
	TxHash       string   `json:"txHash"`
	Successful   bool     `json:"inSuccessfulContractCall"`
	LedgerClosed string   `json:"ledgerClosedAt"`
}

// EventsPage is one answer of GetEvents.
type EventsPage struct {
	Events       []Event `json:"events"`
	LatestLedger int64   `json:"latestLedger"`
	Cursor       string  `json:"cursor"`
}

// ErrTooOld means the server no longer keeps events from the ledger asked
// for; the caller has a gap it cannot fill from this server.
var ErrTooOld = errors.New("the server no longer keeps events from there")

// Events asks for the events of some contracts. Give a start ledger the
// first time and the cursor of the last answer after that; never both.
func (c *Client) Events(
	ctx context.Context, contracts []string, start int64, cursor string,
	limit int,
) (EventsPage, error) {
	p := map[string]any{
		"filters": []any{map[string]any{
			"type": "contract", "contractIds": contracts}},
		"pagination": map[string]any{"limit": limit},
	}
	if cursor != "" {
		p["pagination"].(map[string]any)["cursor"] = cursor
	} else {
		p["startLedger"] = start
	}
	var out EventsPage
	err := c.Call(ctx, "getEvents", p, &out)
	if err != nil && bytes.Contains([]byte(err.Error()), []byte("must be")) {
		return out, errors.Join(ErrTooOld, err)
	}
	return out, err
}

// LatestLedger is the number of the newest ledger the server has.
func (c *Client) LatestLedger(ctx context.Context) (int64, error) {
	var out struct {
		Sequence int64 `json:"sequence"`
	}
	err := c.Call(ctx, "getLatestLedger", nil, &out)
	return out.Sequence, err
}

// Simulation is what the server says a transaction would do.
type Simulation struct {
	Error   string   `json:"error"`
	Events  []string `json:"events"`
	Results []struct {
		Auth []string `json:"auth"`
		XDR  string   `json:"xdr"`
	} `json:"results"`
	TransactionData string `json:"transactionData"`
	MinResourceFee  string `json:"minResourceFee"`
	LatestLedger    int64  `json:"latestLedger"`
}

// Simulate runs a transaction (base64 XDR) without sending it.
func (c *Client) Simulate(
	ctx context.Context, tx string,
) (Simulation, error) {
	// Recording lets a call be checked for approvals that are not at the
	// root (a constructor asks its founders). A call that already has its
	// approvals cannot be recorded again, so it is checked as it stands.
	var out Simulation
	p := map[string]any{"transaction": tx,
		"authMode": "record_allow_nonroot"}
	err := c.Call(ctx, "simulateTransaction", p, &out)
	if err != nil && strings.Contains(err.Error(), "auth footprint") {
		delete(p, "authMode")
		out = Simulation{}
		err = c.Call(ctx, "simulateTransaction", p, &out)
	}
	if err == nil && out.Error != "" &&
		strings.Contains(out.Error, "auth footprint") {
		delete(p, "authMode")
		out = Simulation{}
		err = c.Call(ctx, "simulateTransaction", p, &out)
	}
	if err == nil && out.Error != "" {
		err = errors.New("simulation failed: " + out.Error +
			strings.Join(out.Events, "\n"))
	}
	return out, err
}

// Send submits a signed transaction (base64 XDR) and gives its hash.
func (c *Client) Send(ctx context.Context, tx string) (string, error) {
	var out struct {
		Status string `json:"status"`
		Hash   string `json:"hash"`
		Error  string `json:"errorResultXdr"`
	}
	err := c.Call(ctx, "sendTransaction",
		map[string]any{"transaction": tx}, &out)
	if err != nil {
		return "", err
	}
	if out.Status == "ERROR" || out.Status == "TRY_AGAIN_LATER" {
		return out.Hash, fmt.Errorf("not accepted: %s %s", out.Status,
			out.Error)
	}
	return out.Hash, nil
}

// Outcome is where a sent transaction stands.
type Outcome struct {
	Status    string `json:"status"` // SUCCESS, FAILED or NOT_FOUND
	Ledger    int64  `json:"ledger"`
	ResultXDR string `json:"resultXdr"`
	ReturnXDR string `json:"returnValue,omitempty"`
	// Hash is the transaction's, filled in by Transaction.
	Hash string `json:"-"`
}

// Transaction asks where a sent transaction stands.
func (c *Client) Transaction(
	ctx context.Context, hash string,
) (Outcome, error) {
	var out Outcome
	err := c.Call(ctx, "getTransaction",
		map[string]any{"hash": hash}, &out)
	out.Hash = hash
	return out, err
}

// Wait polls until the transaction is in a ledger or the time is up.
func (c *Client) Wait(
	ctx context.Context, hash string, every time.Duration,
) (Outcome, error) {
	for {
		o, err := c.Transaction(ctx, hash)
		if err != nil {
			return o, err
		}
		if o.Status != "NOT_FOUND" {
			return o, nil
		}
		select {
		case <-ctx.Done():
			return o, ctx.Err()
		case <-time.After(every):
		}
	}
}
