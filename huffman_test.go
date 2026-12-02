package gl3d

import (
	"testing"
)

func TestHuffmanRoundTripAllTables(t *testing.T) {
	for tab, entries := range huffBigTables {
		if entries == nil {
			continue
		}
		linbits := int(huffLinbits[tab])
		for _, e := range entries {
			var w bitWriter
			w.write(int(e.code), int(e.length))
			// 码字之后,每个值先写 linbits 扩展位、再写符号位(非零时),x 先于 y
			extX, extY := 0, 0
			maxExt := (1 << linbits) - 1
			if e.x == 15 && linbits > 0 {
				extX = 3 & maxExt
				w.write(extX, linbits)
			}
			if e.x != 0 {
				w.write(1, 1) // x 为负
			}
			if e.y == 15 && linbits > 0 {
				extY = 1 & maxExt
				w.write(extY, linbits)
			}
			if e.y != 0 {
				w.write(0, 1) // y 为正
			}
			br := &bitReader{data: w.bytes}
			x, y, err := huff.decodePair(br, tab)
			if err != nil {
				t.Fatalf("table %d entry %+v: %v", tab, e, err)
			}
			wantX := int(e.x) + extX
			if e.x != 0 {
				wantX = -wantX
			}
			if x != wantX || y != int(e.y)+extY {
				t.Fatalf("table %d entry %+v: got (%d,%d), want (%d,%d)", tab, e, x, y, wantX, int(e.y)+extY)
			}
		}
	}
}
