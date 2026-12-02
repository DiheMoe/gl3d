package gl3d

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"testing"
)

// chunkReader 按伪随机长度(1..max)分块返回数据。最后一块与 io.EOF 同返——Reader 的合法风格,解码不得依赖"先数据后 EOF"。
type chunkReader struct {
	data []byte
	rng  *rand.Rand
	max  int
}

func (c *chunkReader) Read(p []byte) (int, error) {
	if len(c.data) == 0 {
		return 0, io.EOF
	}
	n := min(1+c.rng.Intn(c.max), len(p), len(c.data))
	copy(p, c.data[:n])
	c.data = c.data[n:]
	if len(c.data) == 0 {
		return n, io.EOF
	}
	return n, nil
}

// stutterReader 隔次返回 (0, nil)。偶发无进展是 Reader 的合法行为,解码须容忍并继续(区别于持续无进展的报错)。
type stutterReader struct {
	r    io.Reader
	idle bool
}

func (s *stutterReader) Read(p []byte) (int, error) {
	if s.idle = !s.idle; s.idle {
		return 0, nil
	}
	return s.r.Read(p)
}

type decodeResult struct {
	pcm                []float64
	frames, decoded    int64
	trimmed            bool
	err                error
	sampleRate, nchans int
}

// decodeWith 以严格模式、bufFrames 个采样帧的输出缓冲完整解码 r。错误存入返回值而非 t.Fatal,供用例断言。
func decodeWith(t *testing.T, r io.Reader, bufFrames int) decodeResult {
	t.Helper()
	ctx := context.Background()
	d, err := NewDecoder(ctx, r, Strict())
	if err != nil {
		return decodeResult{err: err}
	}
	res := decodeResult{sampleRate: d.SampleRate(), nchans: d.Channels()}
	buf := make([]float64, bufFrames*d.Channels())
	for {
		n, err := d.ReadPCM(ctx, buf)
		res.pcm = append(res.pcm, buf[:n*d.Channels()]...)
		if err != nil {
			if err != io.EOF {
				res.err = err
			}
			break
		}
		if n == 0 {
			t.Fatal("no progress: (0, nil)")
		}
	}
	res.frames, res.decoded, res.trimmed = d.Frames(), d.DecodedFrames(), d.Trimmed()
	return res
}

// 流式契约:同一输入无论以何种分块方式送达、用多大的输出缓冲读取,交付的
// PCM、计数与终止状态都必须逐位一致。
func TestStreamingInvarianceMatrix(t *testing.T) {
	files := []string{
		"sine440-stereo-44k1-cbr192.mp3",    // ID3v2 + Info 标签 + gapless 裁剪
		"short-tone-stereo-44k1-cbr192.mp3", // 短输入,裁剪量占整体比例大
		"sine880-mono-11k025-cbr32.mp3",     // 单声道 MPEG-2.5
		"pluck-stereo-8k-cbr16-lame.mp3",    // 无 ID3/Xing 标签,144 B 小帧
	}
	readers := []struct {
		name string
		mk   func(data []byte) io.Reader
	}{
		{"bytes", func(b []byte) io.Reader { return bytes.NewReader(b) }},
		{"onebyte", func(b []byte) io.Reader { return &oneByteReader{r: bytes.NewReader(b)} }},
		{"chunks", func(b []byte) io.Reader { return &chunkReader{data: b, rng: rand.New(rand.NewSource(5)), max: 4096} }},
		{"smallchunks", func(b []byte) io.Reader { return &chunkReader{data: b, rng: rand.New(rand.NewSource(6)), max: 7} }},
		{"stutter", func(b []byte) io.Reader { return &stutterReader{r: bytes.NewReader(b)} }},
		// 每块至多 7 字节,块之间夹着 (0, nil)。凑满一帧要读上百次,其间无进展的次数累计起来
		// 超过判为持续无进展的次数。读到数据时计数要清零,否则解码会误报 io.ErrNoProgress
		{"stutter smallchunks", func(b []byte) io.Reader {
			return &stutterReader{r: &chunkReader{data: b, rng: rand.New(rand.NewSource(7)), max: 7}}
		}},
	}
	for _, file := range files {
		data := readCorpus(t, file)
		want := decodeWith(t, bytes.NewReader(data), 4096)
		if want.err != nil {
			t.Fatalf("%s: reference decode: %v", file, want.err)
		}
		for _, rd := range readers {
			for _, bufFrames := range []int{1, 7, 1152, 4096, 100000} {
				t.Run(fmt.Sprintf("%s/%s/buf%d", file, rd.name, bufFrames), func(t *testing.T) {
					got := decodeWith(t, rd.mk(data), bufFrames)
					if got.err != nil {
						t.Fatalf("err=%v", got.err)
					}
					if got.frames != want.frames || got.decoded != want.decoded || got.trimmed != want.trimmed {
						t.Fatalf("counts (%d, %d, %v), want (%d, %d, %v)",
							got.frames, got.decoded, got.trimmed, want.frames, want.decoded, want.trimmed)
					}
					if !bytes.Equal(float64Bytes(got.pcm), float64Bytes(want.pcm)) {
						t.Fatal("PCM differs from the reference decode")
					}
				})
			}
		}
	}
}
