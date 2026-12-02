package gl3d

import (
	"testing"
)

// bitWriter MSB 优先地写入位,用于构造 side info 测试数据。
type bitWriter struct {
	bytes []byte
	nbits int
}

func (w *bitWriter) write(v, n int) {
	for i := n - 1; i >= 0; i-- {
		if w.nbits%8 == 0 {
			w.bytes = append(w.bytes, 0)
		}
		if v>>i&1 != 0 {
			w.bytes[w.nbits/8] |= 1 << (7 - w.nbits%8)
		}
		w.nbits++
	}
}

func TestBitReader(t *testing.T) {
	b := &bitReader{data: []byte{0b10110011, 0b01000001}}
	if v, err := b.read(1); err != nil || v != 1 {
		t.Fatalf("read(1)=%d,%v", v, err)
	}
	if v, err := b.read(3); err != nil || v != 0b011 {
		t.Fatalf("read(3)=%d,%v", v, err)
	}
	if v, err := b.read(9); err != nil || v != 0b01101000 {
		t.Fatalf("read(9)=%09b,%v want 01101000", v, err)
	}
	if b.bitsLeft() != 3 {
		t.Fatalf("bitsLeft=%d, want 3", b.bitsLeft())
	}
	if v, err := b.read(3); err != nil || v != 1 {
		t.Fatalf("read(3)=%d,%v", v, err)
	}
	if _, err := b.read(1); err == nil {
		t.Fatal("want EOF error")
	}
	if _, err := b.read(33); err == nil {
		t.Fatal("want error for n>32")
	}
}

func TestLSFPreflagModes(t *testing.T) {
	for _, versionBits := range []int{2, 0} {
		for _, mode := range []int{0, 1} {
			for ext := 0; ext < 4; ext++ {
				for _, sfc := range []int{499, 500, 502, 511} {
					h, _ := parseFrameHeader(mkHeader(versionBits, 1, 1, 8, 0, 0, mode, ext, 0))
					data := make([]byte, h.sideInfoSize)
					for ch := 0; ch < 2; ch++ {
						setBits(data, 10+63*ch+12+9+8, 9, sfc)
					}
					var si sideInfo
					if err := parseSideInfo(&h, data, &si); err != nil {
						t.Fatal(err)
					}
					for ch := 0; ch < 2; ch++ {
						want := 0
						if sfc >= 500 && !(mode == 1 && ext&1 != 0 && ch == 1) {
							want = 1
						}
						if got := si.gr[0][ch].preflag; got != want {
							t.Fatalf("version bits %d mode %d ext %d sfc %d channel %d: preflag=%d, want %d", versionBits, mode, ext, sfc, ch, got, want)
						}
					}
				}
			}
		}
	}
}
