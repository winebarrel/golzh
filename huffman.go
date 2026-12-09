package golzh

import (
	"errors"
	"sort"
)

const maxCodeLen = 16

var errBadTable = errors.New("golzh: invalid Huffman table")

// huffDecoder decodes canonical Huffman codes (shorter codes first, and
// symbols in increasing order within a code length), as produced by
// make_table() in LHA.
type huffDecoder struct {
	bits   uint     // lookup table index width (the longest code length)
	table  []uint32 // symbol<<8 | code length; 0 marks an unused entry
	single int      // when >= 0, the only symbol, encoded with zero bits
}

func (h *huffDecoder) setSingle(sym int) {
	h.single = sym
}

func (h *huffDecoder) init(lengths []uint8) error {
	h.single = -1
	var count [maxCodeLen + 1]int
	maxLen := 0
	for _, l := range lengths {
		if l > maxCodeLen {
			return errBadTable
		}
		count[l]++
		if int(l) > maxLen {
			maxLen = int(l)
		}
	}
	if maxLen == 0 {
		return errBadTable
	}
	var next [maxCodeLen + 2]uint32
	code := uint32(0)
	count[0] = 0
	for l := 1; l <= maxLen; l++ {
		code = (code + uint32(count[l-1])) << 1
		next[l] = code
	}
	h.bits = uint(maxLen)
	size := 1 << h.bits
	if cap(h.table) >= size {
		h.table = h.table[:size]
		clear(h.table)
	} else {
		h.table = make([]uint32, size)
	}
	for sym, l := range lengths {
		if l == 0 {
			continue
		}
		c := next[l]
		next[l]++
		if c >= 1<<l {
			return errBadTable // over-subscribed
		}
		shift := h.bits - uint(l)
		start := c << shift
		end := (c + 1) << shift
		v := uint32(sym)<<8 | uint32(l)
		for i := start; i < end; i++ {
			h.table[i] = v
		}
	}
	return nil
}

func (h *huffDecoder) decode(br *bitReader) (int, error) {
	if h.single >= 0 {
		return h.single, nil
	}
	v := h.table[br.peek(h.bits)]
	if v == 0 {
		return 0, errBadTable // incomplete code
	}
	br.skip(uint(v & 0xff))
	return int(v >> 8), nil
}

// canonicalCodes returns the canonical codes for the given code lengths.
func canonicalCodes(lengths []uint8) []uint32 {
	var count [maxCodeLen + 1]int
	for _, l := range lengths {
		count[l]++
	}
	count[0] = 0
	var next [maxCodeLen + 1]uint32
	code := uint32(0)
	for l := 1; l <= maxCodeLen; l++ {
		code = (code + uint32(count[l-1])) << 1
		next[l] = code
	}
	codes := make([]uint32, len(lengths))
	for sym, l := range lengths {
		if l != 0 {
			codes[sym] = next[l]
			next[l]++
		}
	}
	return codes
}

// buildLengths computes Huffman code lengths for freq, limited to maxBits.
// It returns the lengths and the number of symbols that have a code.
// If fewer than two symbols are used, all lengths are zero.
func buildLengths(freq []int, maxBits int) ([]uint8, int) {
	lengths := make([]uint8, len(freq))
	syms := make([]int, 0, len(freq))
	for s, f := range freq {
		if f > 0 {
			syms = append(syms, s)
		}
	}
	n := len(syms)
	if n < 2 {
		return lengths, n
	}
	sort.SliceStable(syms, func(i, j int) bool { return freq[syms[i]] < freq[syms[j]] })

	// Build the Huffman tree with the two-queue method.
	// Nodes 0..n-1 are leaves (in ascending frequency), n.. are internal.
	weight := make([]int, 2*n-1)
	parent := make([]int, 2*n-1)
	for i, s := range syms {
		weight[i] = freq[s]
	}
	li, ii, next := 0, n, n
	pick := func() int {
		if li < n && (ii >= next || weight[li] <= weight[ii]) {
			li++
			return li - 1
		}
		ii++
		return ii - 1
	}
	for next < 2*n-1 {
		a := pick()
		b := pick()
		weight[next] = weight[a] + weight[b]
		parent[a] = next
		parent[b] = next
		next++
	}
	depth := make([]int, 2*n-1)
	for i := 2*n - 3; i >= 0; i-- {
		depth[i] = depth[parent[i]] + 1
	}

	var blCount [maxCodeLen + 2]int
	for i := range n {
		d := depth[i]
		if d > maxBits {
			d = maxBits
		}
		blCount[d]++
	}
	// Fix up the Kraft sum after clamping (as make_len() in ar002 does).
	cum := 0
	for i := maxBits; i > 0; i-- {
		cum += blCount[i] << (maxBits - i)
	}
	for cum != 1<<maxBits {
		blCount[maxBits]--
		for i := maxBits - 1; i > 0; i-- {
			if blCount[i] != 0 {
				blCount[i]--
				blCount[i+1] += 2
				break
			}
		}
		cum--
	}
	// The least frequent symbols get the longest codes.
	k := 0
	for l := maxBits; l > 0; l-- {
		for range blCount[l] {
			lengths[syms[k]] = uint8(l)
			k++
		}
	}
	return lengths, n
}
