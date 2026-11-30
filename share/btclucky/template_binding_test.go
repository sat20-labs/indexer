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
	"github.com/sat20-labs/indexer/common"
)

func TestTemplateConfiguredProviderBinding(t *testing.T) {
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
				key := testCorePubKey(provider)
				service, err := NewTemplateService(BTCLuckyTemplateServiceConfig{Network: test.network, CorePubKey: key})
				if err != nil {
					t.Fatal(err)
				}
				st := service.Status()
				if st.ServiceCorePubKey != key || st.PublicChannelAddress != testPublicChannelAddress(t, test.params, provider) {
					t.Fatalf("configured provider is not template owner: %+v", st)
				}
			}
			for _, key := range []string{"", "invalid", common.GetBootstrapPubKeyForChain(test.params.Name)} {
				service, err := NewTemplateService(BTCLuckyTemplateServiceConfig{Network: test.network, CorePubKey: key, CoinbaseMaturity: 12})
				if err != nil {
					t.Fatal(err)
				}
				if body, _, err := service.TemplateBytes(); err == nil || len(body) != 0 {
					t.Fatal("unbound service cannot publish templates")
				}
				st := service.Status()
				if st.CoinbaseMaturity != 12 || st.ServiceCorePubKey != "" || st.PublicChannelAddress != "" {
					t.Fatalf("unbound info must not imply another Core: %+v", st)
				}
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
