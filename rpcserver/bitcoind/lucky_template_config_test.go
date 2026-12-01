package bitcoind

import (
	"encoding/hex"
	"testing"

	"github.com/sat20-labs/indexer/common"
	"github.com/sat20-labs/indexer/config"
	"github.com/sat20-labs/indexer/share/btclucky"
)

func TestLuckyDefaultChannel(t *testing.T) {
	const mainCore = "03da2321f4500d7bc7075cb04c3105fda024379fa66ebb4cba9a15af91d88ca54f"
	const testCore = "0367f26af23dc40fdad06752c38264fe621b7bbafb1d41ab436b87ded192f1336e"
	for _, tc := range []struct{ network, chain, core string }{
		{"mainnet", "mainnet", mainCore}, {"testnet", "testnet", testCore},
		{"testnet4", "testnet", testCore}, {"regtest", "regtest", testCore},
	} {
		t.Run(tc.network, func(t *testing.T) {
			oldChain := common.CHAIN
			common.CHAIN = tc.chain
			t.Cleanup(func() { common.CHAIN = oldChain })
			params, err := btclucky.BTCChainParams(tc.network)
			if err != nil {
				t.Fatal(err)
			}
			bootstrap := common.GetBootstrapPubKeyForChain(tc.network)
			coreKey, _ := hex.DecodeString(tc.core)
			bootstrapKey, _ := hex.DecodeString(bootstrap)
			want, err := common.GetChannelAddress(bootstrapKey, coreKey, params)
			if err != nil {
				t.Fatal(err)
			}
			for _, identity := range []string{"", bootstrap, tc.core} {
				cfg := &config.YamlConf{Chain: tc.network, PubKey: identity}
				templateCfg, err := luckyTemplateConfig(cfg, nil)
				if err != nil {
					t.Fatal(err)
				}
				svc, err := btclucky.NewTemplateService(templateCfg)
				if err != nil {
					t.Fatal(err)
				}
				status := svc.Status()
				if status.LastError != "" || status.PublicChannelAddress != want {
					t.Fatalf("indexer identity %q changed default pool: %+v", identity, status)
				}
			}
		})
	}
}
