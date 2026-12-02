package gl3d

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// plainReader 隐去底层的 Seek,解码器看到的是不能回退的输入。
type plainReader struct{ io.Reader }

// readSome 从当前位置读至多 n 个采样帧,用给定大小的缓冲。
func readSome(t *testing.T, d *Decoder, n, bufLen int) []float64 {
	t.Helper()
	ctx := context.Background()
	var out []float64
	buf := make([]float64, bufLen)
	for n > 0 {
		want := min(n*d.Channels(), len(buf))
		k, err := d.ReadPCM(ctx, buf[:want])
		out = append(out, buf[:k*d.Channels()]...)
		n -= k
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("ReadPCM: %v", err)
		}
	}
	return out
}

func corpusFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("corpus/synthetic/*.mp3")
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files: %v", err)
	}
	return files
}

// 定位之后的输出与从头顺序解码到同一位置的输出逐位相同。每个语料文件在两种模式下各试
// 一串往前往回交替的位置,包括开头、帧的边界、结尾前后,缓冲大小也轮换,所以直接解码
// 到缓冲与经过队列两条路径都走到。Position、Length 与读到结尾之后再往回定位也在内。
func TestSeekMatchesSequentialDecode(t *testing.T) {
	ctx := context.Background()
	for _, file := range corpusFiles(t) {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range bothModes {
			_, want, err := decodeMode(t, bytes.NewReader(data), m.opts...)
			if err != nil {
				t.Fatalf("%s %s: %v", file, m.name, err)
			}
			d, err := NewDecoder(ctx, bytes.NewReader(data), m.opts...)
			if err != nil {
				t.Fatal(err)
			}
			ch := d.Channels()
			total := int64(len(want) / ch)
			if n, err := d.Length(ctx); err != nil || n != total {
				t.Fatalf("%s %s: Length=(%d, %v), want %d", file, m.name, n, err, total)
			}
			rng := rand.New(rand.NewSource(total))
			positions := []int64{0, 1, 1151, 1152, 1153, total - 1, total, total + 5000, 0, total / 2, total/2 + 7}
			for i := 0; i < 14; i++ {
				positions = append(positions, rng.Int63n(total+1))
			}
			for i, p := range positions {
				if err := d.Seek(ctx, p); err != nil {
					t.Fatalf("%s %s: Seek(%d): %v", file, m.name, p, err)
				}
				if d.Position() != p {
					t.Fatalf("%s %s: Position()=%d after Seek(%d)", file, m.name, d.Position(), p)
				}
				n := 3000
				if i%5 == 4 {
					n = int(total) // 读到结尾,下一次从结尾往回定位
				}
				got := readSome(t, d, n, []int{8192, 2 * ch, 2304 * ch, 100 * ch}[i%4])
				from := min(p, total)
				to := min(from+int64(n), total)
				if !slices.Equal(got, want[from*int64(ch):to*int64(ch)]) {
					t.Fatalf("%s %s: after Seek(%d) read %d values, want the %d values of sequential decode from there",
						file, m.name, p, len(got), (to-from)*int64(ch))
				}
				if wantPos := max(p, to); d.Position() != wantPos {
					t.Fatalf("%s %s: Position()=%d after reading from %d, want %d", file, m.name, d.Position(), p, wantPos)
				}
			}
			if !d.Report().Clean() {
				t.Fatalf("%s %s: report after seeking %+v, want clean", file, m.name, d.Report())
			}
		}
	}
}

// 输入不能回退时,往前定位照样可以,输出与顺序解码逐位相同。往回定位返回
// ErrNotSeekable,位置不变,接着读到的还是原来位置上的采样。
func TestSeekOnPlainReader(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"sine440-stereo-44k1-cbr192.mp3", "sine330-stereo-22k05-cbr64.mp3", "dense5min-stereo-44k1-cbr128-lame.mp3"} {
		data := readCorpus(t, name)
		_, want, err := decodeMode(t, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		d, err := NewDecoder(ctx, plainReader{bytes.NewReader(data)})
		if err != nil {
			t.Fatal(err)
		}
		ch := int64(d.Channels())
		total := int64(len(want)) / ch
		// 近处、远处(要跳过许多帧)与队列之内的往前定位
		for _, p := range []int64{10, 500, 3000, 3010, total / 3, total/3 + 100000, total - 2000} {
			if p > total || p < d.Position() {
				continue
			}
			if err := d.Seek(ctx, p); err != nil {
				t.Fatalf("%s: Seek(%d): %v", name, p, err)
			}
			got := readSome(t, d, 700, 8192)
			if !slices.Equal(got, want[p*ch:min(p+700, total)*ch]) {
				t.Fatalf("%s: forward Seek(%d) on a plain reader differs from sequential decode", name, p)
			}
		}
		pos := d.Position()
		if err := d.Seek(ctx, pos-5000); !errors.Is(err, ErrNotSeekable) {
			t.Fatalf("%s: backward seek on a plain reader: err=%v, want ErrNotSeekable", name, err)
		}
		if d.Position() != pos {
			t.Fatalf("%s: Position()=%d after a failed seek, want %d", name, d.Position(), pos)
		}
		if got := readSome(t, d, 500, 8192); !slices.Equal(got, want[pos*ch:min(pos+500, total)*ch]) {
			t.Fatalf("%s: output after a failed backward seek differs from sequential decode", name)
		}
	}
}

// 流没有声明帧数、输入又不能回退时,Length 在解码到结尾之前是 -1,之后是实际的长度。
// 输入能回退时 Length 分帧到结尾数出来,不改变解码位置。
func TestLengthWithoutDeclaration(t *testing.T) {
	ctx := context.Background()
	data := readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3") // 没有 Xing/Info 帧
	_, want, err := decodeMode(t, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	total := int64(len(want) / 2)

	d, err := NewDecoder(ctx, plainReader{bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := d.Length(ctx); n != -1 || err != nil {
		t.Fatalf("plain reader before the end: Length=(%d, %v), want (-1, nil)", n, err)
	}
	readSome(t, d, int(total)+1, 8192)
	if n, err := d.Length(ctx); n != total || err != nil {
		t.Fatalf("plain reader after the end: Length=(%d, %v), want %d", n, err, total)
	}

	d, err = NewDecoder(ctx, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	first := readSome(t, d, 5000, 8192)
	for i := 0; i < 2; i++ {
		if n, err := d.Length(ctx); n != total || err != nil {
			t.Fatalf("seekable reader: Length=(%d, %v), want %d", n, err, total)
		}
	}
	rest := readSome(t, d, int(total), 2304)
	if !slices.Equal(append(first, rest...), want) || !d.Report().Clean() {
		t.Fatal("output around a Length call differs from sequential decode, or the report is not clean")
	}
}

// free format 的流同样可以定位。
func TestSeekFreeFormat(t *testing.T) {
	ctx := context.Background()
	data := asFreeFormat(t, readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3"))
	_, want, err := decodeMode(t, bytes.NewReader(data), Strict())
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDecoder(ctx, bytes.NewReader(data), Strict())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []int64{100000, 5, 60000, 200000, 0} {
		if err := d.Seek(ctx, p); err != nil {
			t.Fatal(err)
		}
		if got := readSome(t, d, 4000, 8192); !slices.Equal(got, want[p*2:(p+4000)*2]) {
			t.Fatalf("Seek(%d) in a free format stream differs from sequential decode", p)
		}
	}
}

// 跟随格式变化时,定位之后 SampleRate 与 Channels 是目标处的格式。版本或采样率变化处
// 解码状态本来就复位,所以各段里定位之后的输出仍与顺序解码逐位相同。读过下一处变化时
// 照常得到 ErrFormatChanged。
func TestSeekWithFollowFormat(t *testing.T) {
	ctx := context.Background()
	data := cat(
		segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 60),
		segment(t, "sine330-stereo-22k05-cbr64.mp3", 80),
		segment(t, "pluck-stereo-48k-cbr128-lame.mp3", 40),
	)
	_, parts, err := followAll(t, data, Strict())
	if err != nil || len(parts) != 3 {
		t.Fatalf("%d parts, err=%v", len(parts), err)
	}
	starts := []int64{0, int64(len(parts[0].pcm) / parts[0].ch)}
	starts = append(starts, starts[1]+int64(len(parts[1].pcm)/parts[1].ch))
	d, err := NewDecoder(ctx, bytes.NewReader(data), Strict(), FollowFormat())
	if err != nil {
		t.Fatal(err)
	}
	if n, err := d.Length(ctx); err != nil || n != starts[2]+int64(len(parts[2].pcm)/parts[2].ch) {
		t.Fatalf("Length=(%d, %v)", n, err)
	}
	for _, tc := range []struct {
		part int
		off  int64
	}{{2, 9000}, {0, 30000}, {1, 20000}, {1, 5}, {2, 0}, {0, 1}, {1, 0}} {
		p := starts[tc.part] + tc.off
		if err := d.Seek(ctx, p); err != nil {
			t.Fatalf("Seek(%d): %v", p, err)
		}
		w := parts[tc.part]
		if d.SampleRate() != w.rate || d.Channels() != w.ch {
			t.Fatalf("after Seek(%d): %d Hz %d ch, want %d Hz %d ch", p, d.SampleRate(), d.Channels(), w.rate, w.ch)
		}
		got := readSome(t, d, 3000, 8192)
		if !slices.Equal(got, w.pcm[tc.off*int64(w.ch):(tc.off+3000)*int64(w.ch)]) {
			t.Fatalf("Seek(%d) into part %d differs from sequential decode", p, tc.part)
		}
	}
	// 从第一段读过边界
	if err := d.Seek(ctx, starts[1]-100); err != nil {
		t.Fatal(err)
	}
	buf := make([]float64, 8192)
	n, err := d.ReadPCM(ctx, buf)
	if n != 100 || err != nil {
		t.Fatalf("before the boundary: (%d, %v), want (100, nil)", n, err)
	}
	if _, err := d.ReadPCM(ctx, buf); !errors.Is(err, ErrFormatChanged) || d.Channels() != 2 {
		t.Fatalf("at the boundary: err=%v, %d ch, want ErrFormatChanged and 2 ch", err, d.Channels())
	}
}

func TestSeekErrors(t *testing.T) {
	ctx := context.Background()
	data := readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3")
	d, err := NewDecoder(ctx, bytes.NewReader(data), Strict())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Seek(ctx, -1); err == nil {
		t.Fatal("negative position accepted")
	}
	// 取消时定位失败,位置不变,换个 context 可以接着用
	readSome(t, d, 100000, 8192)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := d.Seek(cancelled, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled seek: err=%v", err)
	}
	if d.Position() != 100000 {
		t.Fatalf("Position()=%d after a cancelled seek, want 100000", d.Position())
	}
	if err := d.Seek(ctx, 10); err != nil || d.Position() != 10 {
		t.Fatalf("seek after a cancelled one: err=%v, Position()=%d", err, d.Position())
	}

	// 解码以错误结束之后,Seek 返回同一个错误
	starts, _ := audioFrames(t, data)
	broken := cat(data[:starts[20]], noSync(100), data[starts[20]:])
	d, err = NewDecoder(ctx, bytes.NewReader(broken), Strict())
	if err != nil {
		t.Fatal(err)
	}
	var c *CorruptError
	buf := make([]float64, 8192)
	for err == nil {
		_, err = d.ReadPCM(ctx, buf)
	}
	if !errors.As(err, &c) {
		t.Fatalf("err=%v, want CorruptError", err)
	}
	if serr := d.Seek(ctx, 0); serr != err {
		t.Fatalf("Seek after a terminal error: %v, want %v", serr, err)
	}
	// 严格模式定位途中遇到异常:返回它,位置不变,还能接着解码
	d, err = NewDecoder(ctx, bytes.NewReader(broken), Strict())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Seek(ctx, 100*1152); !errors.As(err, &c) {
		t.Fatalf("seek across damage in strict mode: err=%v, want CorruptError", err)
	}
	if n, err := d.ReadPCM(ctx, buf); n == 0 || err != nil || d.Position() != int64(n) {
		t.Fatalf("after a failed seek: (%d, %v), Position()=%d", n, err, d.Position())
	}
}

// 损坏的流上随意定位和读取不会 panic 或卡住,宽松模式下也不会报格式错误。
func TestSeekOnDamagedStreams(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"sine440-stereo-44k1-cbr192.mp3", "pluck-stereo-48k-cbr128-lame.mp3", "sine330-stereo-22k05-cbr64.mp3", "pluck-stereo-8k-cbr16-lame.mp3"} {
		data := readCorpus(t, name)
		rng := rand.New(rand.NewSource(int64(len(data))))
		for trial := 0; trial < 150; trial++ {
			in := bytes.Clone(data)
			switch rng.Intn(4) {
			case 0:
				in = in[:rng.Intn(len(in)+1)]
			case 1:
				at := rng.Intn(len(in))
				in = cat(in[:at], noSync(1+rng.Intn(300)), in[at:])
			case 2:
				at := rng.Intn(len(in))
				in = cat(in[:at], in[min(at+1+rng.Intn(60), len(in)):])
			default:
				for k := 1 + rng.Intn(40); k > 0; k-- {
					in[rng.Intn(len(in))] ^= 1 << rng.Intn(8)
				}
			}
			for _, m := range bothModes {
				d, err := NewDecoder(ctx, bytes.NewReader(in), m.opts...)
				if err != nil {
					continue
				}
				buf := make([]float64, 4096)
				for step := 0; step < 12; step++ {
					if err := d.Seek(ctx, rng.Int63n(400000)); err != nil {
						if m.name == "lenient" {
							t.Fatalf("%s trial %d: lenient Seek: %v", name, trial, err)
						}
						break
					}
					for k := 0; k < 3; k++ {
						_, err := d.ReadPCM(ctx, buf)
						if err != nil && err != io.EOF && m.name == "lenient" && !errors.Is(err, ErrNoAudio) {
							t.Fatalf("%s trial %d: lenient ReadPCM: %v", name, trial, err)
						}
						if err != nil {
							break
						}
					}
				}
				if n, err := d.Length(ctx); m.name == "lenient" && (err != nil || n < 0) {
					t.Fatalf("%s trial %d: lenient Length=(%d, %v)", name, trial, n, err)
				}
				checkIndex(t, &d.fr)
			}
		}
	}
}

// pipeLike 像管道上的 *os.File:实现了 io.Seeker,但 Seek 总是失败。
type pipeLike struct{ io.Reader }

func (pipeLike) Seek(int64, int) (int64, error) { return 0, errors.New("illegal seek") }

// 实现了 io.Seeker 而实际不能回退的输入,按不能回退处理:Length 不去读流而返回 -1,
// 往回定位返回 ErrNotSeekable,解码照常进行。
func TestSeekerThatCannotSeek(t *testing.T) {
	ctx := context.Background()
	data := readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3")
	_, want, err := decodeMode(t, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDecoder(ctx, pipeLike{bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := d.Length(ctx); n != -1 || err != nil {
		t.Fatalf("Length=(%d, %v), want (-1, nil)", n, err)
	}
	first := readSome(t, d, 30000, 8192)
	if err := d.Seek(ctx, 100); !errors.Is(err, ErrNotSeekable) {
		t.Fatalf("backward seek: err=%v, want ErrNotSeekable", err)
	}
	rest := readSome(t, d, len(want), 8192)
	if !slices.Equal(append(first, rest...), want) {
		t.Fatal("output differs from sequential decode")
	}
}

// failingSource 是可以回退的输入,读到 limit 之后的数据时出错。
type failingSource struct {
	r     *bytes.Reader
	limit int64
	err   error
}

func (s *failingSource) Read(p []byte) (int, error) {
	pos, _ := s.r.Seek(0, io.SeekCurrent)
	if pos >= s.limit {
		return 0, s.err
	}
	if int64(len(p)) > s.limit-pos {
		p = p[:s.limit-pos]
	}
	return s.r.Read(p)
}

func (s *failingSource) Seek(off int64, whence int) (int64, error) { return s.r.Seek(off, whence) }

// 可以回退的输入在后面某处读取出错时,Length 与往前的 Seek 返回这个错误,解码位置不变,
// 接着解码仍然交付出错之前的全部采样。
func TestScanErrorLeavesDecoderUsable(t *testing.T) {
	ctx := context.Background()
	data := readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3")
	boom := errors.New("boom")
	open := func() *Decoder {
		d, err := NewDecoder(ctx, &failingSource{r: bytes.NewReader(data), limit: int64(len(data) * 3 / 4), err: boom})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	drain := func(d *Decoder) (int, error) {
		buf := make([]float64, 8192)
		total := 0
		for {
			n, err := d.ReadPCM(ctx, buf)
			total += n
			if err != nil {
				return total, err
			}
		}
	}
	want, err := drain(open())
	if want == 0 || err != boom {
		t.Fatalf("sequential: %d sample frames, err=%v", want, err)
	}
	d := open()
	if n, err := d.Length(ctx); n != -1 || err != boom {
		t.Fatalf("Length=(%d, %v), want (-1, boom)", n, err)
	}
	if got, err := drain(d); got != want || err != boom {
		t.Fatalf("after Length: %d sample frames, err=%v, want %d and boom", got, err, want)
	}
	d = open()
	readSome(t, d, 5000, 8192)
	if err := d.Seek(ctx, int64(want)+100000); err != boom || d.Position() != 5000 {
		t.Fatalf("Seek past the error: err=%v, Position()=%d, want boom and 5000", err, d.Position())
	}
	if got, err := drain(d); got != want-5000 || err != boom {
		t.Fatalf("after a failed Seek: %d sample frames, err=%v, want %d and boom", got, err, want-5000)
	}
}

// 定位到远超过流尾的位置不会溢出:之后读到的是 io.EOF,还能再往回定位。
func TestSeekFarBeyondEnd(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"sine440-stereo-44k1-cbr192.mp3", "pluck-stereo-8k-cbr16-lame.mp3", "sine880-mono-44k1-cbr96-shine.mp3"} {
		data := readCorpus(t, name)
		_, want, err := decodeMode(t, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		d, err := NewDecoder(ctx, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		ch := d.Channels()
		readSome(t, d, 100, 2*ch)
		for _, p := range []int64{math.MaxInt64, math.MaxInt64 - 1, math.MaxInt64 / 2} {
			if err := d.Seek(ctx, p); err != nil {
				t.Fatalf("%s: Seek(%d): %v", name, p, err)
			}
			if n, err := d.ReadPCM(ctx, make([]float64, 64)); n != 0 || err != io.EOF || d.Position() != p {
				t.Fatalf("%s: after Seek(%d): (%d, %v), Position()=%d, want (0, EOF) and the same position", name, p, n, err, d.Position())
			}
		}
		if err := d.Seek(ctx, 7); err != nil {
			t.Fatal(err)
		}
		if got := readSome(t, d, 2000, 8192); !slices.Equal(got, want[7*ch:2007*ch]) {
			t.Fatalf("%s: output after coming back from beyond the end differs from sequential decode", name)
		}
	}
}

// 跟随格式变化时不知道目标处的格式,preroll 必须够任何一种格式用。free format 的流
// 也一样:帧长固定,但版本与声道数可以变。
func TestPrerollCoversEveryFormatWhenFollowing(t *testing.T) {
	headers := map[string][4]byte{
		"MPEG-1 stereo":   mkHeader(3, 1, 1, 0, 0, 0, 0, 0, 0),
		"MPEG-1 mono":     mkHeader(3, 1, 1, 0, 0, 0, 3, 0, 0),
		"MPEG-2 stereo":   mkHeader(2, 1, 1, 0, 0, 0, 0, 0, 0),
		"MPEG-2 mono":     mkHeader(2, 1, 1, 0, 0, 0, 3, 0, 0),
		"MPEG-2.5 stereo": mkHeader(0, 1, 1, 0, 2, 0, 0, 0, 0),
	}
	for _, base := range []int{60, 300, 1000} {
		need := int64(0)
		ds := map[string]*Decoder{}
		for name, b := range headers {
			h, _ := parseFrameHeader(b)
			d := &Decoder{fr: framer{freeBase: base}, header: h}
			need = max(need, d.preroll())
			ds[name] = d
		}
		for name, d := range ds {
			d.fr.follow = true
			if got := d.preroll(); got < need {
				t.Errorf("free format, %d-byte frames, at %s: preroll %d, but some format needs %d", base, name, got, need)
			}
		}
	}
}

// 定位到的位置正好是格式变化处、而它之前的采样还在队列里时,定位之后也是新格式,
// 接着读不会再得到 ErrFormatChanged。
func TestSeekToFormatBoundaryThroughQueue(t *testing.T) {
	ctx := context.Background()
	data := cat(segment(t, "sine880-mono-44k1-cbr96-shine.mp3", 40), segment(t, "sine330-stereo-22k05-cbr64.mp3", 40))
	_, parts, err := followAll(t, data)
	if err != nil || len(parts) != 2 {
		t.Fatalf("%d parts, err=%v", len(parts), err)
	}
	boundary := int64(40 * 1152)
	d, err := NewDecoder(ctx, bytes.NewReader(data), FollowFormat())
	if err != nil {
		t.Fatal(err)
	}
	// 用小缓冲读到最后一帧的中间,余下的采样留在队列里
	readSome(t, d, int(boundary)-500, 64)
	if err := d.Seek(ctx, boundary); err != nil {
		t.Fatal(err)
	}
	if d.Channels() != 2 || d.SampleRate() != 22050 {
		t.Fatalf("after Seek to the boundary: %d Hz %d ch, want 22050 Hz 2 ch", d.SampleRate(), d.Channels())
	}
	buf := make([]float64, 8192)
	n, err := d.ReadPCM(ctx, buf)
	if err != nil || n == 0 || !slices.Equal(buf[:n*2], parts[1].pcm[:n*2]) {
		t.Fatalf("first read after the boundary: (%d, %v), want the start of the second part", n, err)
	}
}

// countingSeeker 记下 Seek 被调用的次数。
type countingSeeker struct {
	*bytes.Reader
	seeks int
}

func (c *countingSeeker) Seek(off int64, whence int) (int64, error) {
	c.seeks++
	return c.Reader.Seek(off, whence)
}

// 不调用 Seek 与 Length 时,解码器不调用输入的 Seek,哪怕输入实现了 io.Seeker。
func TestSequentialDecodeDoesNotSeek(t *testing.T) {
	for _, m := range bothModes {
		r := &countingSeeker{Reader: bytes.NewReader(readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3"))}
		if _, _, err := decodeMode(t, r, m.opts...); err != nil {
			t.Fatal(err)
		}
		if r.seeks != 0 {
			t.Fatalf("%s: sequential decode called Seek %d times, want 0", m.name, r.seeks)
		}
	}
}

// tellOnly 只能报告当前位置,真正移动位置的 Seek 都失败。
type tellOnly struct{ *bytes.Reader }

func (t tellOnly) Seek(off int64, whence int) (int64, error) {
	if off == 0 && whence == io.SeekCurrent {
		return t.Reader.Seek(0, io.SeekCurrent)
	}
	return 0, errors.New("cannot seek")
}

// 只能报告位置、不能移动位置的输入按不能回退处理,与管道一样。
func TestTellOnlySeeker(t *testing.T) {
	ctx := context.Background()
	data := readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3")
	_, want, err := decodeMode(t, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	d, err := NewDecoder(ctx, tellOnly{bytes.NewReader(data)})
	if err != nil {
		t.Fatal(err)
	}
	if n, err := d.Length(ctx); n != -1 || err != nil {
		t.Fatalf("Length=(%d, %v), want (-1, nil)", n, err)
	}
	first := readSome(t, d, 30000, 8192)
	if err := d.Seek(ctx, 100); !errors.Is(err, ErrNotSeekable) {
		t.Fatalf("backward seek: err=%v, want ErrNotSeekable", err)
	}
	if rest := readSome(t, d, len(want), 8192); !slices.Equal(append(first, rest...), want) {
		t.Fatal("output differs from sequential decode")
	}
}

// onceFailing 是可以回退的输入,第一次读到 at 处时出一次错,之后正常。
type onceFailing struct {
	r     *bytes.Reader
	at    int64
	fired bool
}

func (o *onceFailing) Read(p []byte) (int, error) {
	pos, _ := o.r.Seek(0, io.SeekCurrent)
	if !o.fired && pos+int64(len(p)) > o.at {
		if pos >= o.at {
			o.fired = true
			return 0, errors.New("transient")
		}
		p = p[:o.at-pos]
	}
	return o.r.Read(p)
}

func (o *onceFailing) Seek(off int64, whence int) (int64, error) { return o.r.Seek(off, whence) }

// 源在首帧之后出错,首帧未经确认就被接受。调用 Length 回退之后源恢复了,这时首帧要按
// 普通的帧确认和解码:它的 side information 是坏的,严格模式报告这个损坏,宽松模式丢弃
// 它并记入报告,而不是悄悄跳过。
func TestUnconfirmedFirstFrameAfterLength(t *testing.T) {
	ctx := context.Background()
	data := bytes.Clone(readCorpus(t, "sine440-stereo-44k1-cbr192-shine.mp3"))
	starts, _ := audioFrames(t, data)
	if starts[0] != 0 {
		t.Fatalf("first frame at %d, want 0", starts[0])
	}
	// granule 0 声道 0 的 big_values 在 side information 的第 32 位起,置成 511
	data[8] = 0xFF
	data[9] |= 0x80
	open := func(opts ...Option) *Decoder {
		d, err := NewDecoder(ctx, &onceFailing{r: bytes.NewReader(data), at: int64(starts[1]) + 2}, opts...)
		if err != nil {
			t.Fatal(err)
		}
		if !d.fr.unconfirmed {
			t.Fatal("first frame was confirmed, the test does not reach the unconfirmed path")
		}
		if _, err := d.Length(ctx); err == nil || err.Error() != "transient" {
			t.Fatalf("Length: err=%v, want the transient source error", err)
		}
		return d
	}
	drain := func(d *Decoder) error {
		buf := make([]float64, 8192)
		for {
			if _, err := d.ReadPCM(ctx, buf); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
		}
	}
	var c *CorruptError
	if err := drain(open(Strict())); !errors.As(err, &c) || c.Frame != 0 {
		t.Fatalf("strict: err=%v, want CorruptError at frame 0", err)
	}
	d := open(lenient())
	if err := drain(d); err != nil {
		t.Fatalf("lenient: %v", err)
	}
	if r := d.Report(); r.DroppedFrames != 1 || r.First == nil || r.First.Kind != IssueCorrupt || r.First.Frame != 0 {
		t.Fatalf("lenient report %+v, want the first frame dropped as corrupt", r)
	}

	// 源的错误一直存在时,首帧始终无从确认。调过 Length 之后与顺序解码一样报告源的错误
	boom := errors.New("boom")
	for _, m := range bothModes {
		for _, callLength := range []bool{false, true} {
			d, err := NewDecoder(ctx, &failingSource{r: bytes.NewReader(data), limit: int64(starts[1]) + 2, err: boom}, m.opts...)
			if err != nil {
				t.Fatal(err)
			}
			if callLength {
				if _, err := d.Length(ctx); err != boom {
					t.Fatalf("%s: Length err=%v, want boom", m.name, err)
				}
			}
			if err := drain(d); err != boom {
				t.Fatalf("%s, Length called %v: err=%v, want the persistent source error", m.name, callLength, err)
			}
		}
	}
}

// countingSource 是可以回退的输入,记下读出的字节数。
type countingSource struct {
	*bytes.Reader
	read int64
}

func (c *countingSource) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.read += int64(n)
	return n, err
}

// 顺序解码到很后面再往回定位,只从最近的索引点开始分帧,不从流的开头重读。输出与顺序
// 解码逐位相同,索引有序、不超过上限。
func TestSeekBackAfterLongSequentialDecode(t *testing.T) {
	ctx := context.Background()
	data := readCorpus(t, "dense5min-stereo-44k1-cbr128-lame.mp3")
	_, want, err := decodeMode(t, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	total := int64(len(want) / 2)
	src := &countingSource{Reader: bytes.NewReader(data)}
	d, err := NewDecoder(ctx, src)
	if err != nil {
		t.Fatal(err)
	}
	readSome(t, d, int(total*9/10), 8192)
	// 往回 1 秒:要读的是目标前一个索引间隔加上 preroll 的那几帧,远小于整个文件
	before := src.read
	p := total*9/10 - 44100
	if err := d.Seek(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got := readSome(t, d, 3000, 8192); !slices.Equal(got, want[p*2:(p+3000)*2]) {
		t.Fatalf("Seek(%d) differs from sequential decode", p)
	}
	if n := src.read - before; n > 128<<10 {
		t.Fatalf("seeking back 1 s read %d bytes of a %d-byte file, want at most 128 KiB", n, len(data))
	}
	rng := rand.New(rand.NewSource(21))
	for i := 0; i < 40; i++ {
		p := rng.Int63n(total - 3000)
		if err := d.Seek(ctx, p); err != nil {
			t.Fatalf("Seek(%d): %v", p, err)
		}
		if got := readSome(t, d, 3000, 8192); !slices.Equal(got, want[p*2:(p+3000)*2]) {
			t.Fatalf("Seek(%d) after a long sequential decode differs from sequential decode", p)
		}
	}
	for k := 1; k < d.fr.nIndex; k++ {
		if d.fr.index[k].sample-d.fr.index[k-1].sample < d.fr.indexSpacing {
			t.Fatalf("index points %d and %d are %d samples apart, spacing %d", k-1, k, d.fr.index[k].sample-d.fr.index[k-1].sample, d.fr.indexSpacing)
		}
	}
	if d.fr.nIndex < maxIndexPoints/2 {
		t.Fatalf("only %d index points after decoding a 5-minute stream", d.fr.nIndex)
	}
}

// checkIndex 检查索引有序,相邻两点至少相隔 indexSpacing 个采样。解码器丢弃的帧让帧数
// 回退,同一个位置读两遍时,这样检查才能发现重复记下的点。
func checkIndex(t *testing.T, f *framer) {
	t.Helper()
	for k := 1; k < f.nIndex; k++ {
		if gap := f.index[k].sample - f.index[k-1].sample; gap < f.indexSpacing {
			t.Fatalf("index points %d and %d (samples %d, %d) are closer than the spacing %d",
				k-1, k, f.index[k-1].sample, f.index[k].sample, f.indexSpacing)
		}
	}
}

// 同一段位置读了几遍,每遍的帧数都不同,索引也不会把同一个位置记两次,相邻两点的间隔
// 不小于 indexSpacing。解码时丢弃的帧不计数,之后定位只分帧不解码,经过同一处时帧数就
// 更大,各遍的帧数差也随丢弃的帧数增长。
func TestIndexDoesNotRecordAPositionTwice(t *testing.T) {
	f := newFramer(bytes.NewReader(nil), false, false)
	for _, extra := range []int64{0, 5, 11, 23, 47, 95} {
		for k := int64(0); k < 3000; k++ {
			f.samples, f.frames = k*1152, k+extra
			f.recordIndex()
		}
	}
	if f.nIndex < maxIndexPoints/2 {
		t.Fatalf("%d index points for 600 frames", f.nIndex)
	}
	checkIndex(t, &f)
}
