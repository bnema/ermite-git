// SPDX-License-Identifier: MIT

package git

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func openPackRepo(t *testing.T, entries [][]byte, ids []ObjectID, opts ...Option) *Repo {
	t.Helper()
	var offs []uint64
	pk, idx := buildPack(entries, ids, &offs)
	g := t.TempDir()
	writeFile(t, g+"/HEAD", "ref: refs/heads/main\n")
	writeFile(t, g+"/refs/.keep", "")
	name := fmt.Sprintf("pack-%x", pk[len(pk)-20:])
	writeFile(t, g+"/objects/pack/"+name+".pack", string(pk))
	writeFile(t, g+"/objects/pack/"+name+".idx", string(idx))
	r, err := Open(g, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	return r
}

func TestDeltaChainByteBudget(t *testing.T) {
	const objSize = 1024
	base := bytes.Repeat([]byte("A"), objSize)

	// Identity delta that copies all objSize bytes from its base.
	delta := append(varint(objSize), varint(objSize)...)
	delta = append(delta, copyOp(0, objSize)...)

	// Build a base plus maxDeltaChainMultiplier deltas (each producing objSize bytes).
	// Link k (1-based) materializes (k+1)*objSize cumulative bytes:
	//   - k = maxDeltaChainMultiplier-1 -> exact budget (allowed)
	//   - k = maxDeltaChainMultiplier   -> exceeds budget (ErrTooLarge)
	const steps = maxDeltaChainMultiplier
	entries := make([][]byte, 0, steps+1)
	ids := make([]ObjectID, 0, steps+1)

	baseID := ObjectID{0x01}
	entries = append(entries, entryBytes(int(TypeBlob), len(base), nil, base))
	ids = append(ids, baseID)

	prevID := baseID
	for i := 1; i <= steps; i++ {
		var id ObjectID
		binary.BigEndian.PutUint32(id[:4], uint32(i+1))
		entries = append(entries, entryBytes(objRefDelta, len(delta), prevID[:], delta))
		ids = append(ids, id)
		prevID = id
	}

	r := openPackRepo(t, entries, ids, WithMaxObjectSize(objSize), WithDeltaCacheSize(0))

	// At exact budget: succeeds.
	withinID := ids[maxDeltaChainMultiplier-1]
	typ, got, err := r.ReadObject(withinID, nil)
	if err != nil {
		t.Fatalf("within budget: ReadObject = %v, want nil", err)
	}
	if typ != TypeBlob || !bytes.Equal(got, base) {
		t.Fatalf("within budget: got typ=%v len=%d, want blob len=%d", typ, len(got), len(base))
	}

	// One step over budget: fails with ErrTooLarge even though each individual
	// object is <= maxObject.
	overID := ids[maxDeltaChainMultiplier]
	if _, _, err := r.ReadObject(overID, nil); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("over budget: ReadObject = %v, want ErrTooLarge", err)
	}
}

func TestRefDeltaMultiStepCycle(t *testing.T) {
	body := append(varint(4), varint(4)...)
	body = append(body, 4, 'a', 'b', 'c', 'd')

	for _, n := range []int{2, 3, 40} {
		t.Run(fmt.Sprintf("len=%d", n), func(t *testing.T) {
			ids := make([]ObjectID, n)
			for i := range ids {
				binary.BigEndian.PutUint32(ids[i][:4], uint32(i+1))
			}
			entries := make([][]byte, n)
			for i := range entries {
				nextID := ids[(i+1)%n]
				entries[i] = entryBytes(objRefDelta, len(body), nextID[:], body)
			}

			r := openPackRepo(t, entries, ids)

			for _, call := range []struct {
				name string
				fn   func() error
			}{
				{"ReadObject", func() error { _, _, err := r.ReadObject(ids[0], nil); return err }},
				{"ObjectHeader", func() error { _, _, err := r.ObjectHeader(ids[0]); return err }},
			} {
				err := call.fn()
				if !errors.Is(err, ErrCorrupt) {
					t.Fatalf("%s = %v, want ErrCorrupt", call.name, err)
				}
				if !strings.Contains(err.Error(), "delta cycle") {
					t.Fatalf("%s = %q, want immediate delta cycle error", call.name, err.Error())
				}
			}
		})
	}
}

func TestDeltaChainDepthLimit(t *testing.T) {
	base := []byte("abcd")
	delta := append(varint(4), varint(4)...)
	delta = append(delta, copyOp(0, 4)...)

	const total = maxDeltaDepth + 1
	entries := make([][]byte, 0, total+1)
	ids := make([]ObjectID, 0, total+1)

	var baseID ObjectID
	binary.BigEndian.PutUint32(baseID[:4], 1)
	entries = append(entries, entryBytes(int(TypeBlob), len(base), nil, base))
	ids = append(ids, baseID)

	prevID := baseID
	for i := 1; i <= total; i++ {
		var id ObjectID
		binary.BigEndian.PutUint32(id[:4], uint32(i+1))
		entries = append(entries, entryBytes(objRefDelta, len(delta), prevID[:], delta))
		ids = append(ids, id)
		prevID = id
	}

	r := openPackRepo(t, entries, ids, WithDeltaCacheSize(0))

	// Depth == maxDeltaDepth is accepted.
	if typ, got, err := r.ReadObject(ids[maxDeltaDepth], nil); err != nil || typ != TypeBlob || !bytes.Equal(got, base) {
		t.Fatalf("at maxDeltaDepth: typ=%v len=%d err=%v", typ, len(got), err)
	}

	// Depth == maxDeltaDepth+1 is rejected.
	for _, call := range []struct {
		name string
		fn   func() error
	}{
		{"ReadObject", func() error { _, _, err := r.ReadObject(ids[total], nil); return err }},
		{"ObjectHeader", func() error { _, _, err := r.ObjectHeader(ids[total]); return err }},
	} {
		err := call.fn()
		if !errors.Is(err, ErrCorrupt) {
			t.Fatalf("%s = %v, want ErrCorrupt", call.name, err)
		}
		if !strings.Contains(err.Error(), "delta chain longer than") {
			t.Fatalf("%s = %q, want depth limit error", call.name, err.Error())
		}
	}
}
