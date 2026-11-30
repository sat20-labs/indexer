package btclucky

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/btcsuite/btcd/btcjson"
)

// SubmitResponse follows the Bitcoin Core JSON-RPC submitblock contract.
type SubmitResponse struct {
	JSONRPC string            `json:"jsonrpc"`
	Result  json.RawMessage   `json:"result,omitempty"`
	Error   *btcjson.RPCError `json:"error,omitempty"`
	ID      interface{}       `json:"id"`
}

// BlockTemplate is shared by every miner. Its ETag identifies the exact bytes
// received over HTTP. All transaction data includes witness serialization.
type BlockTemplate struct {
	btcjson.GetBlockTemplateResult
	Network              string   `json:"network"`
	PublicChannelAddress string   `json:"public_channel_address"`
	MerkleBranch         []string `json:"merkle_branch"`
	ID                   string   `json:"-"`
}

type FoundBlockRecord struct {
	lucky        bool
	BlockHash    string `json:"blockHash"`
	BlockHeight  int64  `json:"blockHeight"`
	CoinbaseTxID string `json:"coinbaseTxid"`
	Vout         uint32 `json:"vout"`
	Amount       int64  `json:"amount"`
	// Only the miner supplies the SatoshiNet display address. The Bitcoin
	// output and the chain-committed raw recipient script remain distinct.
	RewardAddress        string    `json:"rewardAddress,omitempty"`
	PublicChannelAddress string    `json:"publicChannelAddress,omitempty"`
	RewardScript         []byte    `json:"rewardScript,omitempty"`
	Submitted            bool      `json:"submitted"`
	SubmitResult         string    `json:"submitResult"`
	CreatedAt            time.Time `json:"createdAt"`
}

type MiningBackend interface {
	CurrentTemplate(context.Context) (*BlockTemplate, error)
	SubmitBlock(context.Context, []byte) (*FoundBlockRecord, error)
}

func cloneFoundBlocks(records []FoundBlockRecord) []FoundBlockRecord {
	out := make([]FoundBlockRecord, len(records))
	copy(out, records)
	for i := range out {
		out[i].RewardScript = bytes.Clone(out[i].RewardScript)
	}
	return out
}
