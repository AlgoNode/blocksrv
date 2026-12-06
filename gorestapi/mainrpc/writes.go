package mainrpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sync"

	"github.com/algorand/conduit/conduit/data"
	"github.com/algorand/go-algorand-sdk/v2/types"

	"github.com/algonode/blocksrv/gorestapi"
	"github.com/algonode/blocksrv/store"
	"github.com/algonode/blocksrv/store/blockcodec"
)

// errBadBlock marks a blob that is malformed in itself (400); chain and
// state mismatches wrap store.ErrConflict (409).
var errBadBlock = errors.New("invalid block")

// blockWriter accepts a block over HTTP only as the next round of the chain:
// round = tip+1, genesis hash = stored genesis, prev = certified digest of the
// stored tip, and a certificate for the same round. Vote signatures are not
// checked (that needs the voters' keys, i.e. a ledger); the writer is the
// local conduit exporter fed by an algod follower that verified them.
// The importer writes through the store directly and skips these checks.
type blockWriter struct {
	db gorestapi.Ledger

	mu        sync.Mutex
	tipRound  uint64
	tipDigest types.Digest
	tipKnown  bool
}

// put validates and stores bData for round. A byte-identical copy of a stored
// round is accepted without a write, so the exporter may resend after a restart.
func (bw *blockWriter) put(ctx context.Context, round uint64, bData []byte, bd *data.BlockData) error {
	gi, ok := bw.db.GetLedgerGenesisInfo()
	if !ok {
		return fmt.Errorf("%w: no genesis stored, PUT /n2/conduit/genesis first", store.ErrConflict)
	}
	if gh := base64.StdEncoding.EncodeToString(bd.BlockHeader.GenesisHash[:]); gh != gi.Hash {
		return fmt.Errorf("%w: block genesis hash %s, store holds %s", store.ErrConflict, gh, gi.Hash)
	}
	dig, err := certDigest(bd, round)
	if err != nil {
		return err
	}

	bw.mu.Lock()
	defer bw.mu.Unlock()

	tip := bw.db.GetLedgerLastBlock()
	hasTip, err := bw.db.HasLedgerBlock(ctx, tip)
	if err != nil {
		return err
	}
	switch {
	case tip == 0 && !hasTip:
		// Empty store: the first block starts the chain.
	case round <= tip:
		return bw.sameAsStored(ctx, round, bData)
	case round != tip+1:
		return fmt.Errorf("%w: round %d is not the next round %d", store.ErrConflict, round, tip+1)
	default:
		prev, err := bw.digestOf(ctx, tip)
		if err != nil {
			return err
		}
		if types.Digest(bd.BlockHeader.Branch) != prev {
			return fmt.Errorf("%w: round %d prev does not match the certified digest of round %d", store.ErrConflict, round, tip)
		}
	}

	if err := bw.db.PutLedgerBlockData(ctx, round, bData); err != nil {
		return err
	}
	bw.tipRound, bw.tipDigest, bw.tipKnown = round, dig, true
	return nil
}

func (bw *blockWriter) sameAsStored(ctx context.Context, round uint64, bData []byte) error {
	has, err := bw.db.HasLedgerBlock(ctx, round)
	if err != nil {
		return err
	}
	if !has {
		return fmt.Errorf("%w: round %d is below the tip and missing; only the importer fills gaps", store.ErrConflict, round)
	}
	cur, closer, err := bw.db.GetLedgerStateDelta(ctx, round)
	if err != nil {
		return err
	}
	defer closer.Close()
	if !bytes.Equal(cur, bData) {
		return fmt.Errorf("%w: round %d is already stored with different content", store.ErrConflict, round)
	}
	return nil
}

// digestOf returns the certified block digest of a stored round, cached for the tip.
func (bw *blockWriter) digestOf(ctx context.Context, round uint64) (types.Digest, error) {
	if bw.tipKnown && bw.tipRound == round {
		return bw.tipDigest, nil
	}
	blob, closer, err := bw.db.GetLedgerStateDelta(ctx, round)
	if err != nil {
		return types.Digest{}, err
	}
	defer closer.Close()
	bd, err := blockcodec.DecodeBlockData(blob)
	if err != nil {
		return types.Digest{}, fmt.Errorf("stored round %d: %w", round, err)
	}
	dig, err := certDigest(bd, round)
	if err != nil {
		return types.Digest{}, fmt.Errorf("%w: stored round %d: %v", store.ErrConflict, round, err)
	}
	bw.tipRound, bw.tipDigest, bw.tipKnown = round, dig, true
	return dig, nil
}

// certDigest returns the proposal digest (= block header hash, which the next
// round's prev must equal) of bd's certificate after checking that the
// certificate is for round. Chaining on the certified digest instead of
// re-hashing the header keeps the check independent of the SDK's header codec.
func certDigest(bd *data.BlockData, round uint64) (types.Digest, error) {
	if bd.Certificate == nil {
		return types.Digest{}, fmt.Errorf("%w: no certificate", errBadBlock)
	}
	cert := *bd.Certificate
	if r, ok := asUint64(cert["rnd"]); !ok || r != round {
		return types.Digest{}, fmt.Errorf("%w: certificate is not for round %d", errBadBlock, round)
	}
	var dig []byte
	switch prop := cert["prop"].(type) {
	case map[interface{}]interface{}:
		dig, _ = prop["dig"].([]byte)
	case map[string]interface{}:
		dig, _ = prop["dig"].([]byte)
	}
	var d types.Digest
	if len(dig) != len(d) {
		return types.Digest{}, fmt.Errorf("%w: certificate has no proposal digest", errBadBlock)
	}
	copy(d[:], dig)
	return d, nil
}

func asUint64(v interface{}) (uint64, bool) {
	switch n := v.(type) {
	case uint64:
		return n, true
	case uint32:
		return uint64(n), true
	case int64:
		return uint64(n), n >= 0
	case int:
		return uint64(n), n >= 0
	}
	return 0, false
}
