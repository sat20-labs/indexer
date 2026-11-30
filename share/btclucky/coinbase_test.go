package btclucky

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/btcsuite/btcd/blockchain"
	"github.com/btcsuite/btcd/btcutil"
	btcchaincfg "github.com/btcsuite/btcd/chaincfg"
	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"
)

func TestCoinbaseRewardScriptCanonicalRoundTrip(t *testing.T) {
	reward := testRewardScript(t)
	const nonce = uint64(97183922880139)
	for _, height := range []int64{1, 16, 17, 128, 32768, 926341} {
		script, err := buildCoinbaseSignatureScript(height, reward, nonce)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseCoinbaseRewardScript(script)
		if err != nil || !bytes.Equal(got, reward) {
			t.Fatalf("height %d: got %x, err %v", height, got, err)
		}
		token := txscript.MakeScriptTokenizer(0, script)
		if !token.Next() || !token.Next() || !token.Next() ||
			token.Opcode() != txscript.OP_DATA_8 || binary.LittleEndian.Uint64(token.Data()) != nonce {
			t.Fatal("extra nonce must be an exact eight-byte little-endian data push")
		}
		got[0] ^= 0x1
		again, err := ParseCoinbaseRewardScript(script)
		if err != nil || !bytes.Equal(again, reward) {
			t.Fatal("parsed reward aliases the original script")
		}
	}
}

func TestCoinbaseRewardScriptRejectsMalformedTaggedAndIgnoresOrdinary(t *testing.T) {
	reward := testRewardScript(t)
	script, err := buildCoinbaseSignatureScript(1, reward, 1)
	if err != nil {
		t.Fatal(err)
	}
	tagEnd := 1 + 1 + len(coinbaseTag)
	rewardOffset := tagEnd + 1 + 8
	for _, test := range []struct {
		name string
		sig  []byte
	}{
		{"legacy without recipient", script[:rewardOffset]},
		{"truncated recipient", script[:len(script)-1]},
		{"trailing push", append(bytes.Clone(script), txscript.OP_0)},
		{"height nonminimal", append([]byte{1, 1}, script[1:]...)},
		{"marker nonminimal", append([]byte{txscript.OP_1, txscript.OP_PUSHDATA1}, script[1:]...)},
		{"nonce nonminimal", append(append(bytes.Clone(script[:tagEnd]), txscript.OP_PUSHDATA1), script[tagEnd:]...)},
		{"recipient nonminimal", append(append(bytes.Clone(script[:rewardOffset]), txscript.OP_PUSHDATA1), script[rewardOffset:]...)},
		{"recipient invalid script", append(bytes.Clone(script[:rewardOffset]), 2, txscript.OP_RETURN, txscript.OP_0)},
		{"script too long", append(bytes.Clone(script), bytes.Repeat([]byte{0}, 100)...)},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, err := ParseCoinbaseRewardScript(test.sig); err == nil || got != nil {
				t.Fatalf("malformed signed reward = %x, %v", got, err)
			}
		})
	}
	for _, unrelated := range [][]byte{
		{txscript.OP_1, txscript.OP_0},
		append([]byte{txscript.OP_1, byte(2 + len(coinbaseTag)), 'x'}, append([]byte(coinbaseTag), 'x')...),
	} {
		if got, err := ParseCoinbaseRewardScript(unrelated); err != nil || got != nil {
			t.Fatalf("unrelated coinbase = %x, %v", got, err)
		}
	}
}

func TestVerifyCoinbaseFormat(t *testing.T) {
	params := &btcchaincfg.MainNetParams
	reward := testRewardScript(t)
	coinbase, err := buildCoinbaseTx(testTemplate(), params, testPublicChannelAddress(t, params, 2), reward, 7)
	if err != nil {
		t.Fatal(err)
	}
	appendCommitment := func(tx *wire.MsgTx) {
		pkScript := append(bytes.Clone(blockchain.WitnessMagicBytes), make([]byte, blockchain.CoinbaseWitnessDataLen)...)
		tx.TxIn[0].Witness = wire.TxWitness{make([]byte, blockchain.CoinbaseWitnessDataLen)}
		tx.AddTxOut(wire.NewTxOut(0, pkScript))
	}
	for _, tc := range []struct {
		name   string
		mutate func(*wire.MsgTx)
		lucky  bool
		bad    bool
	}{
		{name: "one payout", lucky: true},
		{name: "witness commitment", mutate: appendCommitment, lucky: true},
		{name: "ordinary coinbase", mutate: func(tx *wire.MsgTx) {
			tx.TxIn[0].SignatureScript = []byte{txscript.OP_1, txscript.OP_0}
			tx.TxOut[0].PkScript = reward // Ordinary BTC may pay a different type.
		}},
		{name: "not a coinbase", mutate: func(tx *wire.MsgTx) { tx.TxIn[0].PreviousOutPoint.Index = 0 }},
		{name: "missing input", mutate: func(tx *wire.MsgTx) { tx.TxIn[0] = nil }},
		{name: "malformed tag payload", bad: true, mutate: func(tx *wire.MsgTx) {
			sig := tx.TxIn[0].SignatureScript
			tx.TxIn[0].SignatureScript = sig[:len(sig)-1]
		}},
		{name: "no payout", bad: true, mutate: func(tx *wire.MsgTx) { tx.TxOut = nil }},
		{name: "nil payout", bad: true, mutate: func(tx *wire.MsgTx) { tx.TxOut[0] = nil }},
		{name: "zero payout", bad: true, mutate: func(tx *wire.MsgTx) { tx.TxOut[0].Value = 0 }},
		{name: "oversized payout", bad: true, mutate: func(tx *wire.MsgTx) { tx.TxOut[0].Value = btcutil.MaxSatoshi + 1 }},
		{name: "payout not P2WSH", bad: true, mutate: func(tx *wire.MsgTx) { tx.TxOut[0].PkScript = reward }},
		{name: "second payout", bad: true, mutate: func(tx *wire.MsgTx) { tx.AddTxOut(wire.NewTxOut(1, reward)) }},
		{name: "too many outputs", bad: true, mutate: func(tx *wire.MsgTx) {
			appendCommitment(tx)
			appendCommitment(tx)
		}},
		{name: "nil commitment", bad: true, mutate: func(tx *wire.MsgTx) { tx.TxOut = append(tx.TxOut, nil) }},
		{name: "commitment with value", bad: true, mutate: func(tx *wire.MsgTx) {
			appendCommitment(tx)
			tx.TxOut[1].Value = 1
		}},
		{name: "wrong commitment prefix", bad: true, mutate: func(tx *wire.MsgTx) {
			appendCommitment(tx)
			tx.TxOut[1].PkScript[2] ^= 1
		}},
		{name: "commitment with trailing bytes", bad: true, mutate: func(tx *wire.MsgTx) {
			appendCommitment(tx)
			tx.TxOut[1].PkScript = append(tx.TxOut[1].PkScript, txscript.OP_0)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := coinbase.Copy()
			if tc.mutate != nil {
				tc.mutate(tx)
			}
			script, amount, err := VerifyCoinbaseFormat(tx)
			if (err != nil) != tc.bad {
				t.Fatalf("VerifyCoinbaseFormat error = %v, want error %v", err, tc.bad)
			}
			if tc.lucky {
				if !bytes.Equal(script, reward) || amount != tx.TxOut[0].Value {
					t.Fatalf("incorrect reward: %x, %d", script, amount)
				}
			} else if script != nil || amount != 0 {
				t.Fatalf("unexpected reward: %x, %d", script, amount)
			}
		})
	}
}
