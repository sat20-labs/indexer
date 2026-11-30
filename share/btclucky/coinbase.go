package btclucky

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"

	"github.com/btcsuite/btcd/blockchain"
	"github.com/btcsuite/btcd/btcutil"
	"github.com/btcsuite/btcd/txscript"
	"github.com/btcsuite/btcd/wire"
)

const coinbaseTag = "satoshinet"

// ValidateRewardScript accepts the standard SatoshiNet address scripts whose
// opcodes also have their ordinary Bitcoin script encodings. No address
// prefix is needed to validate or compare a script committed on-chain.
func ValidateRewardScript(script []byte) error {
	switch txscript.GetScriptClass(script) {
	case txscript.PubKeyHashTy, txscript.ScriptHashTy, txscript.WitnessV0PubKeyHashTy,
		txscript.WitnessV0ScriptHashTy, txscript.WitnessV1TaprootTy:
		return nil
	default:
		return fmt.Errorf("invalid BTC Lucky SatoshiNet recipient script")
	}
}

func buildCoinbaseSignatureScript(height int64, rewardScript []byte, extraNonce uint64) ([]byte, error) {
	if height <= 0 || height > math.MaxInt32 {
		return nil, fmt.Errorf("invalid BTC Lucky coinbase height %d", height)
	}
	if err := ValidateRewardScript(rewardScript); err != nil {
		return nil, err
	}
	var nonce [8]byte
	binary.LittleEndian.PutUint64(nonce[:], extraNonce)
	script, err := txscript.NewScriptBuilder().AddInt64(height).AddData([]byte(coinbaseTag)).
		AddData(nonce[:]).AddData(rewardScript).Script()
	if err != nil {
		return nil, err
	}
	if len(script) < blockchain.MinCoinbaseScriptLen || len(script) > blockchain.MaxCoinbaseScriptLen {
		return nil, fmt.Errorf("invalid BTC Lucky coinbase script length %d", len(script))
	}
	return script, nil
}

// ParseCoinbaseRewardScript returns the one SatoshiNet payment script bound to
// a coinbase by its positional Lucky marker. An unrelated coinbase returns
// (nil, nil); a recognized marker with invalid framing returns an error.
// Use VerifyCoinbaseFormat to validate the transaction carrying the script.
func ParseCoinbaseRewardScript(signatureScript []byte) ([]byte, error) {
	token := txscript.MakeScriptTokenizer(0, signatureScript)
	if !token.Next() {
		return nil, nil
	}
	heightOp, heightData := token.Opcode(), token.Data()
	heightEnd := token.ByteIndex()
	if !token.Next() || !bytes.Equal(token.Data(), []byte(coinbaseTag)) {
		return nil, nil
	}
	if token.Opcode() != byte(len(coinbaseTag)) ||
		len(signatureScript) < blockchain.MinCoinbaseScriptLen || len(signatureScript) > blockchain.MaxCoinbaseScriptLen {
		return nil, fmt.Errorf("invalid BTC Lucky coinbase marker")
	}
	var height int64
	if heightOp >= txscript.OP_1 && heightOp <= txscript.OP_16 {
		height = int64(heightOp - txscript.OP_1 + 1)
	} else {
		number, err := txscript.MakeScriptNum(heightData, true, 4)
		if err != nil {
			return nil, fmt.Errorf("invalid BTC Lucky coinbase height: %w", err)
		}
		height = int64(number.Int32())
	}
	canonicalHeight, err := txscript.NewScriptBuilder().AddInt64(height).Script()
	if err != nil || height <= 0 || !bytes.Equal(signatureScript[:heightEnd], canonicalHeight) {
		return nil, fmt.Errorf("non-canonical BTC Lucky coinbase height")
	}
	if !token.Next() || token.Opcode() != txscript.OP_DATA_8 {
		return nil, fmt.Errorf("invalid BTC Lucky coinbase extra nonce")
	}
	if !token.Next() || token.Opcode() != byte(len(token.Data())) || !token.Done() {
		return nil, fmt.Errorf("invalid BTC Lucky coinbase recipient framing")
	}
	script := token.Data()
	if err := ValidateRewardScript(script); err != nil {
		return nil, err
	}
	return bytes.Clone(script), nil
}

// VerifyCoinbaseFormat decodes the SatoshiNet recipient and Bitcoin reward
// amount from a structurally valid Lucky coinbase. Unrelated transactions
// return (nil, 0, nil); malformed tagged coinbases return an error. The Bitcoin
// block's validity and the P2WSH output's public-channel identity are checked
// separately by the respective chain and application callers.
func VerifyCoinbaseFormat(tx *wire.MsgTx) (recipient []byte, amount int64, err error) {
	if tx == nil || len(tx.TxIn) != 1 || tx.TxIn[0] == nil || !blockchain.IsCoinBaseTx(tx) {
		return nil, 0, nil
	}
	recipient, err = ParseCoinbaseRewardScript(tx.TxIn[0].SignatureScript)
	if err != nil || recipient == nil {
		return nil, 0, err
	}
	if len(tx.TxOut) == 0 || len(tx.TxOut) > 2 || tx.TxOut[0] == nil ||
		tx.TxOut[0].Value <= 0 || tx.TxOut[0].Value > btcutil.MaxSatoshi || !txscript.IsPayToWitnessScriptHash(tx.TxOut[0].PkScript) {
		return nil, 0, fmt.Errorf("BTC Lucky coinbase must pay its entire reward to P2WSH at vout zero")
	}
	if len(tx.TxOut) == 2 {
		commitment := tx.TxOut[1]
		if commitment == nil || commitment.Value != 0 || len(commitment.PkScript) != blockchain.CoinbaseWitnessPkScriptLength ||
			!bytes.HasPrefix(commitment.PkScript, blockchain.WitnessMagicBytes) {
			return nil, 0, fmt.Errorf("invalid BTC Lucky coinbase witness commitment")
		}
	}
	return recipient, tx.TxOut[0].Value, nil
}
