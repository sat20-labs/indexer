package btclucky

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	btcbtcutil "github.com/btcsuite/btcd/btcutil"
	btcchaincfg "github.com/btcsuite/btcd/chaincfg"
)

func TestTemplateCoinbaseAddress(t *testing.T) {
	for _, test := range []struct {
		network string
		params  *btcchaincfg.Params
	}{
		{"mainnet", &btcchaincfg.MainNetParams},
		{"testnet", &btcchaincfg.TestNet4Params},
		{"regtest", &btcchaincfg.RegressionNetParams},
	} {
		t.Run(test.network, func(t *testing.T) {
			for _, provider := range []byte{2, 3} {
				address := testPublicChannelAddress(t, test.params, provider)
				service, err := NewTemplateService(BTCLuckyTemplateServiceConfig{Network: test.network, CoinbaseAddress: address})
				if err != nil {
					t.Fatal(err)
				}
				st := service.Status()
				if st.PublicChannelAddress != address {
					t.Fatalf("incorrect configured coinbase address: %+v", st)
				}
			}
			service, err := NewTemplateService(BTCLuckyTemplateServiceConfig{Network: test.network, CoinbaseMaturity: 12})
			if err != nil {
				t.Fatal(err)
			}
			if body, _, err := service.TemplateBytes(); err == nil || len(body) != 0 {
				t.Fatal("submit-only service published a template")
			}
			st := service.Status()
			if st.CoinbaseMaturity != 12 || st.PublicChannelAddress != "" {
				t.Fatalf("incorrect submit-only status: %+v", st)
			}
		})
	}
}

func TestSharedPoolTemplate(t *testing.T) {
	const poolAddress = "bc1qmgactfmdfympq5tqld7rc53y4dphvdyqnmtuuv9jwgpn7hqwr2kss26dls"
	params := &btcchaincfg.MainNetParams
	wantScript, err := CoinbasePkScript(poolAddress, params)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Method != "getblocktemplate" {
			t.Errorf("unexpected Bitcoin RPC: %q, %v", request.Method, err)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": testTemplate(), "error": nil, "id": request.ID})
	}))
	defer server.Close()
	service, err := NewTemplateService(BTCLuckyTemplateServiceConfig{
		Network: "mainnet", CoinbaseAddress: poolAddress,
	})
	if err != nil {
		t.Fatal(err)
	}
	service.client = rpcClientForTest(t, server)
	st := service.Status()
	if st.PublicChannelAddress != poolAddress || st.LastError != "" {
		t.Fatalf("incorrect pool status: %+v", st)
	}
	body, tag, err := service.TemplateBytes()
	if err != nil || tag == "" {
		t.Fatalf("template: %v", err)
	}
	var result APIResponse[*BlockTemplate]
	if err := json.Unmarshal(body, &result); err != nil || result.Data == nil || result.Data.PublicChannelAddress != poolAddress {
		t.Fatalf("shared pool missing from template: %v", err)
	}
	coinbase, _, err := result.Data.work(params, testRewardScript(t), 1)
	if err != nil || !bytes.Equal(coinbase.TxOut[0].PkScript, wantScript) {
		t.Fatalf("coinbase did not pay the shared pool: %v", err)
	}

	for _, tc := range []struct{ name, address string }{
		{"invalid-address", "not-an-address"},
		{"wrong-network", testPublicChannelAddress(t, &btcchaincfg.TestNet4Params, 2)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service, err := NewTemplateService(BTCLuckyTemplateServiceConfig{
				Network: "mainnet", CoinbaseAddress: tc.address,
			})
			if err == nil || service != nil {
				t.Fatalf("accepted invalid coinbase address %q", tc.address)
			}
		})
	}
}

func TestTemplateETagAndSubmitFailoverPreserveSolvedCoinbase(t *testing.T) {
	params := &btcchaincfg.RegressionNetParams
	firstAddress := testPublicChannelAddress(t, params, 2)
	nextAddress := testPublicChannelAddress(t, params, 3)
	first, err := newBlockTemplate(testTemplate(), "regtest", firstAddress)
	if err != nil {
		t.Fatal(err)
	}
	next, err := newBlockTemplate(testTemplate(), "regtest", nextAddress)
	if err != nil {
		t.Fatal(err)
	}
	var templateCalls int
	primaryRaw := make(chan []byte, 1)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/btc/lucky/template":
			templateCalls++
			switch templateCalls {
			case 1:
				w.Header().Set("ETag", `"first"`)
				_ = json.NewEncoder(w).Encode(APIResponse[*BlockTemplate]{Data: first})
			case 2:
				if r.Header.Get("If-None-Match") != `"first"` {
					t.Error("miner did not revalidate original ETag")
				}
				w.WriteHeader(http.StatusNotModified)
			case 3:
				w.Header().Set("ETag", `"next"`)
				_ = json.NewEncoder(w).Encode(APIResponse[*BlockTemplate]{Data: next})
			default:
				t.Error("unexpected template lookup")
			}
		case "/v3/bitcoin/block/submit":
			jsonBody, _ := io.ReadAll(r.Body)
			primaryRaw <- jsonBody
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			t.Errorf("unexpected primary path %s", r.URL.Path)
		}
	}))
	defer primary.Close()

	backend := NewHTTPTemplateBackend(primary.URL, time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	template, err := backend.CurrentTemplate(ctx)
	if err != nil || template.PublicChannelAddress != firstAddress {
		t.Fatalf("template from primary: %v", err)
	}
	unchanged, err := backend.CurrentTemplate(ctx)
	if err != nil || unchanged != template {
		t.Fatalf("304 did not retain template: %v", err)
	}
	recip := testRewardScript(t)
	coinbase, header, err := template.work(params, recip, 5)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := template.blockBytes(coinbase, header)
	if err != nil {
		t.Fatal(err)
	}
	block, err := btcbtcutil.NewBlockFromBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := backend.CurrentTemplate(ctx)
	if err != nil || updated.PublicChannelAddress != nextAddress {
		t.Fatalf("updated template from primary: %v", err)
	}
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/bitcoin/block/submit":
			body, _ := io.ReadAll(r.Body)
			if !bytes.Equal(<-primaryRaw, body) {
				t.Error("backup received different submission bytes")
			}
			var req struct {
				JSONRPC, Method, ID string
				Params              []string
			}
			if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" || req.Method != "submitblock" ||
				len(req.Params) != 1 || req.Params[0] != fmt.Sprintf("%x", raw) {
				t.Errorf("backup did not receive the original full block via submitblock")
			}
			fmt.Fprintf(w, `{"jsonrpc":"2.0","result":"duplicate","id":%q}`, req.ID)
		case "/btc/block/blockhash/1":
			_ = json.NewEncoder(w).Encode(APIResponse[string]{Data: block.Hash().String()})
		default:
			t.Errorf("backup must not serve templates: %s", r.URL.Path)
		}
	}))
	defer backup.Close()
	backend.SetSubmitURLs([]string{backup.URL + "/v3/bitcoin/block/submit"})
	record, err := backend.SubmitBlock(ctx, raw)
	if err != nil || record == nil || !record.Submitted || record.PublicChannelAddress != firstAddress ||
		!bytes.Equal(record.RewardScript, recip) {
		t.Fatalf("original coinbase did not survive template replacement and failover: %+v, %v", record, err)
	}
}
