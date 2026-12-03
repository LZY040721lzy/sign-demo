package main

// 纯 Go 的 deflate 编码器，输出与 zlib（level 6，默认参数）逐字节一致。
//
// 为什么必须自己写：Go 标准库的 compress/flate 是另一套实现——哈希函数、匹配策略、
// Huffman 构建都和 zlib 不同，同一份数据压出来的字节不同（hexbody_std.go 里有对照）。
// 而 Java 的 GZIPOutputStream 内部调的就是 zlib，要和它逐字节一致，只能把 zlib
// 的算法本身搬过来。下面每个常量、每处判断都照 zlib 1.2.11+ 的 deflate.c / trees.c 移植。
//
// level 6 的配置：good_match=8, max_lazy=16, nice_match=128, max_chain=128。

const (
	literals    = 256
	lengthCodes = 29
	lCodes      = literals + 1 + lengthCodes // 286
	dCodes      = 30
	blCodes     = 19
	heapSize    = 2*lCodes + 1 // 573
	maxBits     = 15
	maxBLBits   = 7

	endBlock = 256

	minMatch  = 3
	maxMatch  = 258
	winSize   = 32768
	winMask   = winSize - 1
	minLook   = maxMatch + minMatch + 1 // 262
	maxDist   = winSize - minLook       // 32506
	hashBits  = 15
	hashSize  = 1 << hashBits
	hashMask  = hashSize - 1
	hashShift = 5 // (hashBits + minMatch - 1) / minMatch
	tooFar    = 4096

	goodMatch = 8
	maxLazy   = 16
	niceMatch = 128
	maxChain  = 128

	// litBufSize = 1 << (memLevel + 6)，memLevel 默认 8。
	// 每攒满 litBufSize-1 个符号就切一个块，与 zlib 的 block 边界一致。
	litBufSize = 1 << 14
	symLimit   = litBufSize - 1
)

var blOrder = [blCodes]int{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}

var extraLBits = [lengthCodes]int{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
var extraDBits = [dCodes]int{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6, 7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13}

var (
	baseLength [lengthCodes]int
	baseDist   [dCodes]int
	lengthTab  [256]byte
	distTab    [512]byte
	zeroExtra  = make([]int, blCodes)

	staticLTree []ctNode
	staticDTree []ctNode
)

func init() {
	// 生成 length / distance 码表，算法与 zlib 的 tr_static_init 相同。
	length := 0
	code := 0
	for ; code < lengthCodes-1; code++ {
		baseLength[code] = length
		for n := 0; n < (1 << extraLBits[code]); n++ {
			lengthTab[length] = byte(code)
			length++
		}
	}
	lengthTab[length-1] = byte(code)

	dist := 0
	for code = 0; code < 16; code++ {
		baseDist[code] = dist
		for n := 0; n < (1 << extraDBits[code]); n++ {
			distTab[dist] = byte(code)
			dist++
		}
	}
	dist >>= 7
	for ; code < dCodes; code++ {
		baseDist[code] = dist << 7
		for n := 0; n < (1 << (extraDBits[code] - 7)); n++ {
			distTab[256+dist] = byte(code)
			dist++
		}
	}

	staticLTree = makeStaticLTree()
	staticDTree = makeStaticDTree()
}

type ctNode struct {
	freq uint32
	code uint16
	len  uint16
	dad  uint16
}

// biReverse 位反转：deflate 的位流是低位先写，码表里存反转后的形式。
func biReverse(code uint32, length uint) uint32 {
	var res uint32
	for {
		res |= code & 1
		code >>= 1
		res <<= 1
		length--
		if length == 0 {
			break
		}
	}
	return res >> 1
}

// genCodes 由码长生成 canonical Huffman 码。
func genCodes(tree []ctNode, maxCode int, blCount []int) {
	var nextCode [maxBits + 2]uint16
	var code uint16
	for bits := 1; bits <= maxBits; bits++ {
		code = (code + uint16(blCount[bits-1])) << 1
		nextCode[bits] = code
	}
	for n := 0; n <= maxCode; n++ {
		l := tree[n].len
		if l == 0 {
			continue
		}
		tree[n].code = uint16(biReverse(uint32(nextCode[l]), uint(l)))
		nextCode[l]++
	}
}

// makeStaticLTree 固定 Huffman 字面树：0-143 八位、144-255 九位、256-279 七位、280-287 八位。
func makeStaticLTree() []ctNode {
	t := make([]ctNode, lCodes+2)
	var blCount [maxBits + 2]int
	for n := 0; n <= 143; n++ {
		t[n].len = 8
		blCount[8]++
	}
	for n := 144; n <= 255; n++ {
		t[n].len = 9
		blCount[9]++
	}
	for n := 256; n <= 279; n++ {
		t[n].len = 7
		blCount[7]++
	}
	for n := 280; n <= 287; n++ {
		t[n].len = 8
		blCount[8]++
	}
	genCodes(t, lCodes+1, blCount[:])
	return t
}

// makeStaticDTree 固定距离树：全部 5 位。
func makeStaticDTree() []ctNode {
	t := make([]ctNode, dCodes+2)
	var blCount [maxBits + 2]int
	for n := 0; n < dCodes; n++ {
		t[n].len = 5
		blCount[5]++
	}
	genCodes(t, dCodes-1, blCount[:])
	return t
}

func distCodeOf(dist int) int {
	if dist < 256 {
		return int(distTab[dist])
	}
	return int(distTab[256+(dist>>7)])
}

// treeBuilder 复刻 zlib 的 build_tree / gen_bitlen：最小堆建树 + 码长溢出修正。
type treeBuilder struct {
	heap      []int
	depth     []byte
	heapLen   int
	heapMax   int
	blCount   []int
	optLen    int64
	staticLen int64
}

func newTreeBuilder() *treeBuilder {
	return &treeBuilder{
		heap:    make([]int, heapSize+2),
		depth:   make([]byte, heapSize+2),
		blCount: make([]int, maxBits+2),
	}
}

func (tb *treeBuilder) smaller(tree []ctNode, n, m int) bool {
	if tree[n].freq != tree[m].freq {
		return tree[n].freq < tree[m].freq
	}
	return tb.depth[n] <= tb.depth[m]
}

func (tb *treeBuilder) pqdownheap(tree []ctNode, k int) {
	v := tb.heap[k]
	j := k << 1
	for j <= tb.heapLen {
		if j < tb.heapLen && tb.smaller(tree, tb.heap[j+1], tb.heap[j]) {
			j++
		}
		if tb.smaller(tree, v, tb.heap[j]) {
			break
		}
		tb.heap[k] = tb.heap[j]
		k = j
		j <<= 1
	}
	tb.heap[k] = v
}

func (tb *treeBuilder) build(tree []ctNode, elems, maxLength int, extraTab []int, extraBase int, stree []ctNode) int {
	maxCode := -1
	tb.heapLen = 0
	tb.heapMax = heapSize
	for n := 0; n < elems; n++ {
		if tree[n].freq != 0 {
			tb.heapLen++
			tb.heap[tb.heapLen] = n
			maxCode = n
			tb.depth[n] = 0
		} else {
			tree[n].len = 0
		}
	}
	// 至少要有两个叶子，否则树建不起来（zlib 会补一个频率为 1 的占位节点）。
	for tb.heapLen < 2 {
		node := 0
		if maxCode < 2 {
			maxCode++
			node = maxCode
		}
		tb.heapLen++
		tb.heap[tb.heapLen] = node
		tree[node].freq = 1
		tb.depth[node] = 0
		tb.optLen--
		if stree != nil {
			tb.staticLen -= int64(stree[node].len)
		}
	}
	for n := tb.heapLen / 2; n >= 1; n-- {
		tb.pqdownheap(tree, n)
	}
	node := elems
	for {
		n := tb.heap[1]
		tb.heap[1] = tb.heap[tb.heapLen]
		tb.heapLen--
		tb.pqdownheap(tree, 1)
		m := tb.heap[1]
		tb.heapMax--
		tb.heap[tb.heapMax] = n
		tb.heapMax--
		tb.heap[tb.heapMax] = m
		tree[node].freq = tree[n].freq + tree[m].freq
		dn, dm := tb.depth[n], tb.depth[m]
		if dn < dm {
			dn = dm
		}
		tb.depth[node] = dn + 1
		tree[n].dad = uint16(node)
		tree[m].dad = uint16(node)
		tb.heap[1] = node
		node++
		tb.pqdownheap(tree, 1)
		if tb.heapLen < 2 {
			break
		}
	}
	tb.heapMax--
	tb.heap[tb.heapMax] = tb.heap[1]
	tb.genBitlen(tree, maxCode, maxLength, extraTab, extraBase, stree)
	genCodes(tree, maxCode, tb.blCount)
	return maxCode
}

func (tb *treeBuilder) genBitlen(tree []ctNode, maxCode, maxLength int, extraTab []int, extraBase int, stree []ctNode) {
	for bits := 0; bits <= maxBits; bits++ {
		tb.blCount[bits] = 0
	}
	tree[tb.heap[tb.heapMax]].len = 0
	overflow := 0
	for h := tb.heapMax + 1; h < heapSize; h++ {
		n := tb.heap[h]
		bits := int(tree[tree[n].dad].len) + 1
		if bits > maxLength {
			bits = maxLength
			overflow++
		}
		tree[n].len = uint16(bits)
		if n > maxCode {
			continue
		}
		tb.blCount[bits]++
		xbits := 0
		if n >= extraBase {
			xbits = extraTab[n-extraBase]
		}
		f := int64(tree[n].freq)
		tb.optLen += f * int64(bits+xbits)
		if stree != nil {
			tb.staticLen += f * int64(int(stree[n].len)+xbits)
		}
	}
	if overflow == 0 {
		return
	}
	// 码长超过上限时按 zlib 的方式重新分配。
	for overflow > 0 {
		bits := maxLength - 1
		for tb.blCount[bits] == 0 {
			bits--
		}
		tb.blCount[bits]--
		tb.blCount[bits+1] += 2
		tb.blCount[maxLength]--
		overflow -= 2
	}
	h := heapSize
	for bits := maxLength; bits != 0; bits-- {
		n := tb.blCount[bits]
		for n != 0 {
			h--
			m := tb.heap[h]
			if m > maxCode {
				continue
			}
			if int(tree[m].len) != bits {
				tb.optLen += (int64(bits) - int64(tree[m].len)) * int64(tree[m].freq)
				tree[m].len = uint16(bits)
			}
			n--
		}
	}
}

type token struct {
	dist uint16 // 0 表示字面量
	lc   uint16 // 字面量值，或 匹配长度-minMatch
}

type deflater struct {
	window    []byte
	pos       int
	lookahead int

	head []int32
	prev []int32
	insH uint32

	matchStart     int
	matchLength    int
	prevLength     int
	prevMatch      int
	matchAvailable bool

	tokens     []token
	blockStart int

	out []byte
	bb  uint64
	bc  uint

	tb   *treeBuilder
	dynL []ctNode
	dynD []ctNode
	bl   []ctNode
}

func newDeflater(src []byte) *deflater {
	d := &deflater{
		window:      src,
		head:        make([]int32, hashSize),
		prev:        make([]int32, winSize),
		matchLength: minMatch - 1,
		prevLength:  minMatch - 1,
		tokens:      make([]token, 0, symLimit+8),
		tb:          newTreeBuilder(),
	}
	d.dynL = make([]ctNode, 2*lCodes+1)
	d.dynD = make([]ctNode, 2*dCodes+1)
	d.bl = make([]ctNode, 2*blCodes+1)
	// zlib 在 fill_window 首次调用时用前两个字节预热哈希。
	if len(src) >= 2 {
		d.insH = ((d.insH << hashShift) ^ uint32(src[0])) & hashMask
		d.insH = ((d.insH << hashShift) ^ uint32(src[1])) & hashMask
	}
	return d
}

func deflateLevel6(src []byte) []byte {
	return newDeflater(src).run()
}

// insertString 把当前位置挂进哈希链，返回插入前的链头（0 表示 NIL）。
func (d *deflater) insertString(str int) int {
	d.insH = ((d.insH << hashShift) ^ uint32(d.window[str+minMatch-1])) & hashMask
	head := d.head[d.insH]
	d.prev[str&winMask] = head
	d.head[d.insH] = int32(str)
	return int(head)
}

// longestMatch 在哈希链上找最长匹配，与 zlib 的 longest_match 语义一致：
// 相同长度保留先找到的（即更近的），命中 nice_match 立即停。
func (d *deflater) longestMatch(curMatch int) int {
	chain := maxChain
	if d.prevLength >= goodMatch {
		chain >>= 2
	}
	nice := niceMatch
	if nice > d.lookahead {
		nice = d.lookahead
	}
	bestLen := d.prevLength
	if bestLen < minMatch {
		bestLen = minMatch - 1
	}
	if bestLen >= nice {
		return bestLen
	}

	limit := 0
	if d.pos > maxDist {
		limit = d.pos - maxDist
	}
	maxLen := maxMatch
	if maxLen > d.lookahead {
		maxLen = d.lookahead
	}

	w := d.window
	start := d.pos
	best := bestLen

	for {
		// 快速排除：先比首尾几个字节，省掉大部分比较。
		if w[curMatch+best] == w[start+best] &&
			w[curMatch+best-1] == w[start+best-1] &&
			w[curMatch] == w[start] &&
			w[curMatch+1] == w[start+1] {
			n := 2
			for n < maxLen && w[curMatch+n] == w[start+n] {
				n++
			}
			if n > best {
				best = n
				d.matchStart = curMatch
				if n >= nice {
					break
				}
			}
		}
		curMatch = int(d.prev[curMatch&winMask])
		if curMatch <= limit {
			break
		}
		chain--
		if chain == 0 {
			break
		}
	}
	if best > d.lookahead {
		best = d.lookahead
	}
	return best
}

func (d *deflater) tallyLit(c byte) {
	d.tokens = append(d.tokens, token{dist: 0, lc: uint16(c)})
}

func (d *deflater) tallyDist(dist, lc int) {
	d.tokens = append(d.tokens, token{dist: uint16(dist), lc: uint16(lc)})
}

// run 是 zlib 的 deflate_slow：一步延迟匹配，用「下一个位置是否更长」决定当前是否输出匹配。
func (d *deflater) run() []byte {
	d.lookahead = len(d.window)

	for d.lookahead != 0 {
		hashHead := 0
		if d.lookahead >= minMatch {
			hashHead = d.insertString(d.pos)
		}

		d.prevLength = d.matchLength
		d.prevMatch = d.matchStart
		d.matchLength = minMatch - 1

		if hashHead != 0 && d.prevLength < maxLazy && d.pos-hashHead <= maxDist {
			d.matchLength = d.longestMatch(hashHead)
			// 3 字节匹配但距离超过 TOO_FAR，压缩收益为负，zlib 直接放弃。
			if d.matchLength == minMatch && d.pos-d.matchStart > tooFar {
				d.matchLength = minMatch - 1
			}
		}

		if d.prevLength >= minMatch && d.matchLength <= d.prevLength {
			maxInsert := d.pos + d.lookahead - minMatch
			d.tallyDist(d.pos-1-d.prevMatch, d.prevLength-minMatch)
			d.lookahead -= d.prevLength - 1
			d.prevLength -= 2
			for {
				d.pos++
				if d.pos <= maxInsert {
					d.insertString(d.pos)
				}
				d.prevLength--
				if d.prevLength == 0 {
					break
				}
			}
			d.matchAvailable = false
			d.matchLength = minMatch - 1
			d.pos++
			if len(d.tokens) == symLimit {
				d.flushBlock(false)
			}
		} else if d.matchAvailable {
			d.tallyLit(d.window[d.pos-1])
			d.pos++
			d.lookahead--
			if len(d.tokens) == symLimit {
				d.flushBlock(false)
			}
		} else {
			d.matchAvailable = true
			d.pos++
			d.lookahead--
		}
	}

	if d.matchAvailable {
		d.tallyLit(d.window[d.pos-1])
		d.matchAvailable = false
	}
	d.flushBlock(true)
	return d.out
}

func (d *deflater) sendBits(value uint32, length uint) {
	d.bb |= uint64(value) << d.bc
	d.bc += length
	for d.bc >= 8 {
		d.out = append(d.out, byte(d.bb))
		d.bb >>= 8
		d.bc -= 8
	}
}

func (d *deflater) sendCode(c ctNode) {
	d.sendBits(uint32(c.code), uint(c.len))
}

func (d *deflater) biWindup() {
	for d.bc > 0 {
		d.out = append(d.out, byte(d.bb))
		d.bb >>= 8
		if d.bc > 8 {
			d.bc -= 8
		} else {
			d.bc = 0
		}
	}
	d.bb = 0
	d.bc = 0
}

func (d *deflater) scanTree(tree []ctNode, maxCode int) {
	prevLen := -1
	nextLen := int(tree[0].len)
	count := 0
	maxCount := 7
	minCount := 4
	if nextLen == 0 {
		maxCount = 138
		minCount = 3
	}
	tree[maxCode+1].len = 0xffff
	for n := 0; n <= maxCode; n++ {
		curLen := nextLen
		nextLen = int(tree[n+1].len)
		count++
		if count < maxCount && curLen == nextLen {
			continue
		} else if count < minCount {
			d.bl[curLen].freq += uint32(count)
		} else if curLen != 0 {
			if curLen != prevLen {
				d.bl[curLen].freq++
			}
			d.bl[16].freq++
		} else if count <= 10 {
			d.bl[17].freq++
		} else {
			d.bl[18].freq++
		}
		count = 0
		prevLen = curLen
		if nextLen == 0 {
			maxCount = 138
			minCount = 3
		} else if curLen == nextLen {
			maxCount = 6
			minCount = 3
		} else {
			maxCount = 7
			minCount = 4
		}
	}
}

func (d *deflater) sendTree(tree []ctNode, maxCode int) {
	prevLen := -1
	nextLen := int(tree[0].len)
	count := 0
	maxCount := 7
	minCount := 4
	if nextLen == 0 {
		maxCount = 138
		minCount = 3
	}
	tree[maxCode+1].len = 0xffff
	for n := 0; n <= maxCode; n++ {
		curLen := nextLen
		nextLen = int(tree[n+1].len)
		count++
		if count < maxCount && curLen == nextLen {
			continue
		} else if count < minCount {
			for i := 0; i < count; i++ {
				d.sendCode(d.bl[curLen])
			}
		} else if curLen != 0 {
			if curLen != prevLen {
				d.sendCode(d.bl[curLen])
				count--
			}
			d.sendCode(d.bl[16])
			d.sendBits(uint32(count-3), 2)
		} else if count <= 10 {
			d.sendCode(d.bl[17])
			d.sendBits(uint32(count-3), 3)
		} else {
			d.sendCode(d.bl[18])
			d.sendBits(uint32(count-11), 7)
		}
		count = 0
		prevLen = curLen
		if nextLen == 0 {
			maxCount = 138
			minCount = 3
		} else if curLen == nextLen {
			maxCount = 6
			minCount = 3
		} else {
			maxCount = 7
			minCount = 4
		}
	}
}

func (d *deflater) sendAllTrees(lcodes, dcodes, blcodes int) {
	d.sendBits(uint32(lcodes-257), 5)
	d.sendBits(uint32(dcodes-1), 5)
	d.sendBits(uint32(blcodes-4), 4)
	for rank := 0; rank < blcodes; rank++ {
		d.sendBits(uint32(d.bl[blOrder[rank]].len), 3)
	}
	d.sendTree(d.dynL, lcodes-1)
	d.sendTree(d.dynD, dcodes-1)
}

func (d *deflater) compressBlock(ltree, dtree []ctNode) {
	for _, tk := range d.tokens {
		if tk.dist == 0 {
			d.sendCode(ltree[int(tk.lc)])
			continue
		}
		lc := int(tk.lc)
		code := int(lengthTab[lc])
		d.sendCode(ltree[code+literals+1])
		if extra := extraLBits[code]; extra != 0 {
			d.sendBits(uint32(lc-baseLength[code]), uint(extra))
		}
		dist := int(tk.dist) - 1
		dc := distCodeOf(dist)
		d.sendCode(dtree[dc])
		if extra := extraDBits[dc]; extra != 0 {
			d.sendBits(uint32(dist-baseDist[dc]), uint(extra))
		}
	}
	d.sendCode(ltree[endBlock])
}

func (d *deflater) writeStored(last bool) {
	hdr := uint32(0)
	if last {
		hdr = 1
	}
	d.sendBits(hdr, 3) // BTYPE=00
	d.biWindup()
	n := d.pos - d.blockStart
	d.out = append(d.out, byte(n), byte(n>>8), byte(^uint16(n)), byte(^uint16(n)>>8))
	d.out = append(d.out, d.window[d.blockStart:d.pos]...)
}

// flushBlock 复刻 zlib 的 _tr_flush_block：先算三种编码方式的代价，再挑最小的。
func (d *deflater) flushBlock(last bool) {
	for i := 0; i < lCodes; i++ {
		d.dynL[i].freq = 0
	}
	for i := 0; i < dCodes; i++ {
		d.dynD[i].freq = 0
	}
	for i := 0; i < blCodes; i++ {
		d.bl[i].freq = 0
	}
	for _, tk := range d.tokens {
		if tk.dist == 0 {
			d.dynL[tk.lc].freq++
		} else {
			d.dynL[int(lengthTab[tk.lc])+literals+1].freq++
			d.dynD[distCodeOf(int(tk.dist)-1)].freq++
		}
	}
	d.dynL[endBlock].freq++

	d.tb.optLen = 0
	d.tb.staticLen = 0
	lMax := d.tb.build(d.dynL, lCodes, maxBits, extraLBits[:], literals+1, staticLTree)
	dMax := d.tb.build(d.dynD, dCodes, maxBits, extraDBits[:], 0, staticDTree)

	d.scanTree(d.dynL, lMax)
	d.scanTree(d.dynD, dMax)
	d.tb.build(d.bl, blCodes, maxBLBits, zeroExtra, 0, nil)

	maxBlindex := blCodes - 1
	for ; maxBlindex >= 3; maxBlindex-- {
		if d.bl[blOrder[maxBlindex]].len != 0 {
			break
		}
	}
	d.tb.optLen += int64(3*(maxBlindex+1) + 5 + 5 + 4)

	optLenb := (d.tb.optLen + 3 + 7) >> 3
	staticLenb := (d.tb.staticLen + 3 + 7) >> 3
	if staticLenb <= optLenb {
		optLenb = staticLenb
	}
	storedLen := int64(d.pos - d.blockStart)

	lastBit := uint32(0)
	if last {
		lastBit = 1
	}

	switch {
	case storedLen+4 <= optLenb:
		d.writeStored(last)
	case staticLenb == optLenb:
		d.sendBits(uint32(1)<<1|lastBit, 3) // BTYPE=01 固定 Huffman
		d.compressBlock(staticLTree, staticDTree)
	default:
		d.sendBits(uint32(2)<<1|lastBit, 3) // BTYPE=10 动态 Huffman
		d.sendAllTrees(lMax+1, dMax+1, maxBlindex+1)
		d.compressBlock(d.dynL, d.dynD)
	}

	d.tokens = d.tokens[:0]
	d.blockStart = d.pos
	if last {
		d.biWindup()
	}
}
