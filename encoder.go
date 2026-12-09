package golzh

import (
	"errors"
	"io"
	"math/bits"
)

const (
	encHashBits   = 15
	encHashSize   = 1 << encHashBits
	encMaxChain   = 256
	encNiceMatch  = lhMaxMatch
	encBlockLimit = 1 << 15 // tokens per block (must be < 65536)
	encTooFar     = 4096    // a 3-byte match farther than this is not worth it
)

// lhEncoder compresses data into the -lh4- .. -lh7- format.
type lhEncoder struct {
	bw      *bitWriter
	dicBits uint
	wsize   int
	np      int
	pbit    uint

	win  []byte // 2*wsize bytes of history and lookahead
	end  int    // bytes valid in win
	cur  int    // current position in win
	head []int32
	prev []int32

	// lazy matching state
	prevLen   int
	prevDist  int
	available bool // win[cur-1] is not yet emitted

	tokens []uint32 // c | p<<10
	cFreq  [lhNC]int
	pFreq  [lhMaxNP]int

	closed bool
	err    error
}

func newLHEncoder(w io.Writer, dicBits uint) *lhEncoder {
	e := &lhEncoder{
		bw:      newBitWriter(w),
		dicBits: dicBits,
		wsize:   1 << dicBits,
		tokens:  make([]uint32, 0, encBlockLimit),
	}
	e.np, e.pbit = lhParams(dicBits)
	e.win = make([]byte, 2*e.wsize)
	e.head = make([]int32, encHashSize)
	e.prev = make([]int32, e.wsize)
	for i := range e.head {
		e.head[i] = -1
	}
	return e
}

func (e *lhEncoder) Write(p []byte) (int, error) {
	if e.closed {
		return 0, errors.New("golzh: write to closed compressor")
	}
	if e.err != nil {
		return 0, e.err
	}
	n := len(p)
	for len(p) > 0 {
		if e.end == len(e.win) {
			e.slide()
		}
		k := copy(e.win[e.end:], p)
		e.end += k
		p = p[k:]
		e.process(false)
		if e.err != nil {
			return n - len(p), e.err
		}
	}
	return n, nil
}

func (e *lhEncoder) Close() error {
	if e.closed {
		return e.err
	}
	e.closed = true
	e.process(true)
	if e.available {
		e.emitLiteral(e.win[e.cur-1])
		e.available = false
	}
	if len(e.tokens) > 0 {
		e.sendBlock()
	}
	if err := e.bw.flush(); err != nil && e.err == nil {
		e.err = err
	}
	return e.err
}

func (e *lhEncoder) slide() {
	w := e.wsize
	copy(e.win, e.win[w:e.end])
	e.end -= w
	e.cur -= w
	for i, v := range e.head {
		if v >= int32(w) {
			e.head[i] = v - int32(w)
		} else {
			e.head[i] = -1
		}
	}
	for i, v := range e.prev {
		if v >= int32(w) {
			e.prev[i] = v - int32(w)
		} else {
			e.prev[i] = -1
		}
	}
}

func (e *lhEncoder) hash(pos int) int {
	v := uint32(e.win[pos])<<16 | uint32(e.win[pos+1])<<8 | uint32(e.win[pos+2])
	return int((v * 2654435761) >> (32 - encHashBits))
}

func (e *lhEncoder) insert(pos int) {
	if pos+2 >= e.end {
		return
	}
	h := e.hash(pos)
	e.prev[pos&(e.wsize-1)] = e.head[h]
	e.head[h] = int32(pos)
}

// findMatch returns the longest match for pos among earlier positions.
// pos must already be inserted.
func (e *lhEncoder) findMatch(pos int) (length, dist int) {
	maxLen := min(lhMaxMatch, e.end-pos)
	if maxLen < lhThreshold {
		return 0, 0
	}
	limit := pos - (e.wsize - 1)
	cand := int(e.prev[pos&(e.wsize-1)])
	win := e.win
	for chain := encMaxChain; cand >= 0 && cand >= limit && chain > 0; chain-- {
		if win[cand+length] == win[pos+length] && win[cand] == win[pos] {
			l := 0
			for l < maxLen && win[cand+l] == win[pos+l] {
				l++
			}
			if l > length {
				length = l
				dist = pos - cand
				if l >= maxLen || l >= encNiceMatch {
					break
				}
			}
		}
		next := int(e.prev[cand&(e.wsize-1)])
		if next >= cand {
			break
		}
		cand = next
	}
	if length < lhThreshold || (length == lhThreshold && dist > encTooFar) {
		return 0, 0
	}
	return length, dist
}

func (e *lhEncoder) process(final bool) {
	for e.cur < e.end && (final || e.end-e.cur > lhMaxMatch) {
		e.insert(e.cur)
		length, dist := 0, 0
		if e.prevLen < encNiceMatch {
			length, dist = e.findMatch(e.cur)
		}
		if e.available && e.prevLen >= lhThreshold && length <= e.prevLen {
			// emit the previous match, which starts at cur-1
			e.emitMatch(e.prevLen, e.prevDist)
			stop := e.cur - 1 + e.prevLen
			for p := e.cur + 1; p < stop; p++ {
				e.insert(p)
			}
			e.cur = stop
			e.available = false
			e.prevLen = 0
			continue
		}
		if e.available {
			e.emitLiteral(e.win[e.cur-1])
		}
		e.available = true
		e.prevLen = length
		e.prevDist = dist
		e.cur++
	}
}

func (e *lhEncoder) emitLiteral(b byte) {
	e.tokens = append(e.tokens, uint32(b))
	e.cFreq[b]++
	if len(e.tokens) >= encBlockLimit {
		e.sendBlock()
	}
}

func (e *lhEncoder) emitMatch(length, dist int) {
	c := length - lhThreshold + 256
	p := dist - 1
	e.tokens = append(e.tokens, uint32(c)|uint32(p)<<10)
	e.cFreq[c]++
	e.pFreq[bits.Len(uint(p))]++
	if len(e.tokens) >= encBlockLimit {
		e.sendBlock()
	}
}

func onlySymbol(freq []int) int {
	for s, f := range freq {
		if f > 0 {
			return s
		}
	}
	return 0
}

func (e *lhEncoder) writePtLen(lens []uint8, nbit uint, special int) {
	bw := e.bw
	n := len(lens)
	for n > 0 && lens[n-1] == 0 {
		n--
	}
	bw.putBits(nbit, uint32(n))
	i := 0
	for i < n {
		k := lens[i]
		i++
		if k <= 6 {
			bw.putBits(3, uint32(k))
		} else {
			bw.putBits(uint(k-3), 1<<(k-3)-2)
		}
		if i == special {
			for i < 6 && lens[i] == 0 {
				i++
			}
			bw.putBits(2, uint32(i-3))
		}
	}
}

func cLenRuns(cLen []uint8, fn func(sym int, extraBits uint, extra uint32)) {
	n := len(cLen)
	for n > 0 && cLen[n-1] == 0 {
		n--
	}
	i := 0
	for i < n {
		k := cLen[i]
		i++
		if k != 0 {
			fn(int(k)+2, 0, 0)
			continue
		}
		count := 1
		for i < n && cLen[i] == 0 {
			i++
			count++
		}
		switch {
		case count <= 2:
			for range count {
				fn(0, 0, 0)
			}
		case count <= 18:
			fn(1, 4, uint32(count-3))
		case count == 19:
			fn(0, 0, 0)
			fn(1, 4, 15)
		default:
			fn(2, lhCBit, uint32(count-20))
		}
	}
}

func (e *lhEncoder) sendBlock() {
	bw := e.bw
	cLen, nc := buildLengths(e.cFreq[:], maxCodeLen)
	pLen, npUsed := buildLengths(e.pFreq[:e.np], maxCodeLen)

	bw.putBits(16, uint32(len(e.tokens)))

	if nc < 2 {
		bw.putBits(lhTBit, 0)
		bw.putBits(lhTBit, 0)
		bw.putBits(lhCBit, 0)
		bw.putBits(lhCBit, uint32(onlySymbol(e.cFreq[:])))
	} else {
		var tFreq [lhNT]int
		cLenRuns(cLen, func(sym int, _ uint, _ uint32) { tFreq[sym]++ })
		tLen, nt := buildLengths(tFreq[:], maxCodeLen)
		if nt < 2 {
			bw.putBits(lhTBit, 0)
			bw.putBits(lhTBit, uint32(onlySymbol(tFreq[:])))
		} else {
			e.writePtLen(tLen, lhTBit, 3)
		}
		tCode := canonicalCodes(tLen)
		n := len(cLen)
		for n > 0 && cLen[n-1] == 0 {
			n--
		}
		bw.putBits(lhCBit, uint32(n))
		cLenRuns(cLen, func(sym int, extraBits uint, extra uint32) {
			bw.putBits(uint(tLen[sym]), tCode[sym])
			bw.putBits(extraBits, extra)
		})
	}

	if npUsed < 2 {
		bw.putBits(e.pbit, 0)
		bw.putBits(e.pbit, uint32(onlySymbol(e.pFreq[:e.np])))
	} else {
		e.writePtLen(pLen, e.pbit, -1)
	}

	cCode := canonicalCodes(cLen)
	pCode := canonicalCodes(pLen)
	for _, t := range e.tokens {
		c := t & 0x3ff
		bw.putBits(uint(cLen[c]), cCode[c])
		if c >= 256 {
			p := t >> 10
			j := bits.Len32(p)
			bw.putBits(uint(pLen[j]), pCode[j])
			if j > 1 {
				bw.putBits(uint(j-1), p)
			}
		}
	}

	e.tokens = e.tokens[:0]
	clear(e.cFreq[:])
	clear(e.pFreq[:])
	if e.err == nil && bw.err != nil {
		e.err = bw.err
	}
}
