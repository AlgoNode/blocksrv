package mainrpc

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/algorand/conduit/conduit/data"
	"github.com/algorand/go-algorand-sdk/v2/encoding/msgpack"
	"github.com/algorand/go-algorand-sdk/v2/types"

	"github.com/algonode/blocksrv/store"
)

var testGH = types.Digest(sha256.Sum256([]byte("test genesis")))

var testGenesis = store.GenesisInfo{ID: "net-v1", Hash: base64.StdEncoding.EncodeToString(testGH[:])}

// mainnetGenesis is the real mainnet-v1.0 genesis identity of the testdata blocks.
var mainnetGenesis = store.GenesisInfo{ID: "mainnet-v1.0", Hash: "wGHE2Pwdvd7S12BL5FaOP20EGYesN73ktiC1qzkkit8="}

func testDigest(round uint64) types.Digest {
	return types.Digest(sha256.Sum256([]byte(fmt.Sprint("block", round))))
}

// chainBlob builds a BlockData for round with prev and a certificate whose proposal digest is dig.
func chainBlob(round uint64, prev, dig types.Digest) []byte {
	return chainBlobWith(round, prev, testGH, map[string]interface{}{
		"rnd":  round,
		"prop": map[string]interface{}{"dig": dig[:]},
	})
}

func chainBlobWith(round uint64, prev, gh types.Digest, cert map[string]interface{}) []byte {
	bd := data.BlockData{
		BlockHeader: types.BlockHeader{Round: types.Round(round), Branch: types.BlockHash(prev), GenesisHash: gh},
		Delta:       &types.LedgerStateDelta{Hdr: &types.BlockHeader{Round: types.Round(round)}},
	}
	if cert != nil {
		bd.Certificate = &cert
	}
	return msgpack.Encode(bd)
}

func mainnetBlob(t *testing.T, round uint64) []byte {
	t.Helper()
	b, err := os.ReadFile(fmt.Sprintf("testdata/mainnet-%d.msgp", round))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func put(h http.Handler, round uint64, blob []byte) (int, string) {
	rec := do(h, http.MethodPut, fmt.Sprintf("/n2/conduit/blockdata/%d", round), blob)
	return rec.Code, rec.Body.String()
}

// The testdata blocks are real mainnet rounds (payset, delta and votes removed):
// each round's prev equals the previous round's certified proposal digest.
func TestRealMainnetChain(t *testing.T) {
	l := &stubLedger{genInfo: &mainnetGenesis}
	h := newRouter(t, l)
	for r := uint64(67600000); r <= 67600002; r++ {
		if code, body := put(h, r, mainnetBlob(t, r)); code != 200 {
			t.Fatalf("round %d: %d %s", r, code, body)
		}
	}
	if l.last != 67600002 {
		t.Fatalf("tip = %d", l.last)
	}
}

func TestRealMainnetSkippedRoundIs409(t *testing.T) {
	l := &stubLedger{genInfo: &mainnetGenesis}
	h := newRouter(t, l)
	if code, _ := put(h, 67600000, mainnetBlob(t, 67600000)); code != 200 {
		t.Fatal(code)
	}
	if code, _ := put(h, 67600002, mainnetBlob(t, 67600002)); code != http.StatusConflict {
		t.Fatalf("gap: %d", code)
	}
}

// A cold writer (fresh process) reads the tip's digest from the store.
func TestTipDigestLoadedFromStore(t *testing.T) {
	l := &stubLedger{genInfo: &mainnetGenesis, blocks: map[uint64][]byte{67600000: mainnetBlob(t, 67600000)}, last: 67600000}
	h := newRouter(t, l)
	if code, body := put(h, 67600001, mainnetBlob(t, 67600001)); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	l2 := &stubLedger{genInfo: &mainnetGenesis, blocks: map[uint64][]byte{67600000: mainnetBlob(t, 67600000)}, last: 67600000}
	bad := chainBlobWith(67600001, testDigest(1), types.Digest(mustDecodeGH(t)), map[string]interface{}{
		"rnd": uint64(67600001), "prop": map[string]interface{}{"dig": testDigest(2)},
	})
	if code, _ := put(newRouter(t, l2), 67600001, bad); code != http.StatusConflict {
		t.Fatalf("forged prev against stored tip: %d", code)
	}
}

func mustDecodeGH(t *testing.T) [32]byte {
	b, err := base64.StdEncoding.DecodeString(mainnetGenesis.Hash)
	if err != nil {
		t.Fatal(err)
	}
	var d [32]byte
	copy(d[:], b)
	return d
}

func TestBlockWriteRules(t *testing.T) {
	seed := func() (*stubLedger, http.Handler) {
		l := &stubLedger{genInfo: &testGenesis}
		h := newRouter(t, l)
		for r := uint64(10); r <= 12; r++ {
			if code, body := put(h, r, chainBlob(r, testDigest(r-1), testDigest(r))); code != 200 {
				t.Fatalf("seed %d: %d %s", r, code, body)
			}
		}
		return l, h
	}

	cases := []struct {
		name  string
		round uint64
		blob  []byte
		want  int
	}{
		{"next round", 13, chainBlob(13, testDigest(12), testDigest(13)), 200},
		{"far future round", 67640000, chainBlob(67640000, testDigest(12), testDigest(67640000)), http.StatusConflict},
		{"forged prev", 13, chainBlob(13, testDigest(99), testDigest(13)), http.StatusConflict},
		{"other genesis", 13, chainBlobWith(13, testDigest(12), types.Digest{1}, map[string]interface{}{"rnd": uint64(13), "prop": map[string]interface{}{"dig": testDigest(13)}}), http.StatusConflict},
		{"no certificate", 13, chainBlobWith(13, testDigest(12), testGH, nil), http.StatusBadRequest},
		{"certificate for another round", 13, chainBlobWith(13, testDigest(12), testGH, map[string]interface{}{"rnd": uint64(14), "prop": map[string]interface{}{"dig": testDigest(13)}}), http.StatusBadRequest},
		{"certificate without digest", 13, chainBlobWith(13, testDigest(12), testGH, map[string]interface{}{"rnd": uint64(13)}), http.StatusBadRequest},
		{"identical resend of tip", 12, chainBlob(12, testDigest(11), testDigest(12)), 200},
		{"identical resend below tip", 10, chainBlob(10, testDigest(9), testDigest(10)), 200},
		{"overwrite stored round", 11, chainBlob(11, testDigest(10), testDigest(77)), http.StatusConflict},
		{"hole below tip", 5, chainBlob(5, testDigest(4), testDigest(5)), http.StatusConflict},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l, h := seed()
			stored := map[uint64][]byte{}
			for k, v := range l.blocks {
				stored[k] = v
			}
			nPuts := len(l.puts)
			code, body := put(h, tc.round, tc.blob)
			if code != tc.want {
				t.Fatalf("code = %d (%s), want %d", code, body, tc.want)
			}
			if tc.want != 200 || tc.round <= 12 {
				// refused or resent: nothing written, tip and stored rounds unchanged
				if len(l.puts) != nPuts || l.last != 12 {
					t.Fatalf("store changed: puts %d->%d tip %d", nPuts, len(l.puts), l.last)
				}
				for k, v := range stored {
					if !bytes.Equal(l.blocks[k], v) {
						t.Fatalf("round %d changed", k)
					}
				}
			}
		})
	}
}

func TestBlockWriteNeedsGenesis(t *testing.T) {
	l := &stubLedger{noGen: true}
	if code, _ := put(newRouter(t, l), 1, chainBlob(1, testDigest(0), testDigest(1))); code != http.StatusConflict {
		t.Fatalf("no genesis: %d", code)
	}
	if len(l.puts) != 0 {
		t.Fatal("block written without genesis")
	}
}

func TestSameGenesisIsNoOp(t *testing.T) {
	g := types.Genesis{SchemaID: "v1", Network: "net"}
	gh := g.Hash()
	info := store.GenesisInfo{ID: g.ID(), Hash: base64.StdEncoding.EncodeToString(gh[:])}
	l := &stubLedger{genInfo: &info, genErr: fmt.Errorf("store must not be called")}
	if rec := do(newRouter(t, l), http.MethodPut, "/n2/conduit/genesis", msgpack.Encode(g)); rec.Code != 200 {
		t.Fatalf("same genesis: %d %s", rec.Code, rec.Body.String())
	}
}
