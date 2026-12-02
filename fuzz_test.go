package gl3d

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"runtime/metrics"
	"testing"
	"time"
)

// fuzz 目标分工:FuzzParseTags 覆盖标签与帧头解析,FuzzFrameData 在一组合法
// 帧头下变异 side information 与 main data(帧数据处理),FuzzStream 覆盖任意
// 字节流的完整流式解码。后两者都在严格与宽松两种模式下运行。

// fuzzResult 是一次完整解码的摘要。PCM 只保留 FNV-1a 哈希,不留存输出,使单个
// 输入的内存只反映解码器本身。报告的字段取自终止时的 Report,解码器没有建成时
// 保持零值。
type fuzzResult struct {
	class                     string // errClass 的终止类别
	frames, decoded, samples  int64
	trimmed                   bool
	nchans                    int
	hash                      uint64
	clean                     bool   // 报告没有异常
	midstream                 int64  // 流中间跳过的标签个数
	trailing                  TagSet // 尾部标签
	first                     Issue  // 第一处异常,没有时为零值
	dropped, skipped, resyncs int64  // 宽松模式丢弃的帧、跳过的字节与重新同步的次数
	concealed, crcErrors      int64  // 宽松模式容错的 granule 数与 CRC 不符的帧数
	truncated                 bool   // 流在帧、帧头或标签中间结束
	emphasis                  int    // 首帧的 emphasis 字段
}

// fuzzDecode 以 bufFrames 个采样帧的输出缓冲和 opts 选项完整解码 r,并检查任何输入
// 都必须成立的不变量:错误归入规定类别(无音频、不支持、截断、损坏、资源限制)、
// 输出无 NaN/Inf、不出现无进展的 (0, nil)、交付样本数与计数自洽。
func fuzzDecode(t *testing.T, r io.Reader, bufFrames int, opts ...Option) fuzzResult {
	t.Helper()
	ctx := context.Background()
	res := fuzzResult{hash: 14695981039346656037}
	finish := func(err error) fuzzResult {
		switch res.class = errClass(err); res.class {
		case "ok", "noaudio", "unsupported", "truncated", "corrupt", "limit":
		default:
			t.Fatalf("unclassified error: %s", res.class)
		}
		return res
	}
	d, err := NewDecoder(ctx, r, opts...)
	if err != nil {
		return finish(err)
	}
	res.nchans = d.Channels()
	buf := make([]float64, bufFrames*res.nchans)
	for {
		n, err := d.ReadPCM(ctx, buf)
		for _, v := range buf[:n*res.nchans] {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				t.Fatalf("sample %d is %v", res.samples, v)
			}
			bits := math.Float64bits(v)
			for i := 0; i < 8; i++ {
				res.hash = (res.hash ^ bits&0xFF) * 1099511628211
				bits >>= 8
			}
			res.samples++
		}
		if err != nil {
			if err == io.EOF {
				err = nil
			}
			res.frames, res.decoded, res.trimmed = d.Frames(), d.DecodedFrames(), d.Trimmed()
			rep := d.Report()
			res.clean, res.midstream, res.trailing = rep.Clean(), rep.MidstreamTags, rep.TrailingTags
			res.dropped, res.skipped, res.resyncs = rep.DroppedFrames, rep.SkippedBytes, rep.Resyncs
			res.concealed, res.crcErrors = rep.ConcealedGranules, rep.CRCErrors
			res.truncated, res.emphasis = rep.Truncated, rep.Emphasis
			if rep.First != nil {
				res.first = *rep.First
			}
			if res.samples != res.frames*int64(res.nchans) || res.frames > res.decoded {
				t.Fatalf("delivered %d samples, Frames()=%d × %d channels, DecodedFrames()=%d",
					res.samples, res.frames, res.nchans, res.decoded)
			}
			return finish(err)
		}
		if n == 0 {
			t.Fatal("no progress: (0, nil)")
		}
	}
}

// fuzzInputDeadline 是单个 fuzz 输入的执行上限。Go fuzz 引擎不会识别卡住的
// 输入,所以由独立 goroutine 计时。超时即 panic,使 worker 崩溃,引擎据此把
// 该输入保存为 crasher。计时不依赖被测解码器自己的取消检查。
const fuzzInputDeadline = 10 * time.Second

// fuzzAllocBudget 是单个 fuzz 输入允许的堆分配总量。一个解码器实例构造时约
// 分配 200 KB,稳态解码不分配。预算留出量级余量,超出即视为失控分配,并作为
// 可复现的 crasher 保存。
const fuzzAllocBudget = 16 << 20

func heapAllocated() uint64 {
	s := []metrics.Sample{{Name: "/gc/heap/allocs:bytes"}}
	metrics.Read(s)
	return s[0].Value.Uint64()
}

// withLimits 在单输入的时间期限与分配预算下运行 fn。
func withLimits(t *testing.T, fn func()) {
	t.Helper()
	timer := time.AfterFunc(fuzzInputDeadline, func() {
		panic(fmt.Sprintf("fuzz input still running after %v: hang", fuzzInputDeadline))
	})
	defer timer.Stop()
	before := heapAllocated()
	fn()
	if a := heapAllocated() - before; a > fuzzAllocBudget {
		t.Fatalf("input allocated %d bytes, budget %d", a, fuzzAllocBudget)
	}
}

func fuzzSeedFile(f *testing.F, name string, limit int) []byte {
	f.Helper()
	data, err := os.ReadFile("corpus/synthetic/" + name)
	if err != nil {
		f.Fatal(err)
	}
	return data[:min(limit, len(data))]
}

func FuzzParseTags(f *testing.F) {
	f.Add(rawID3v2(4, 0x10, []byte("TIT2\x00\x00\x00\x05\x00\x00\x03gl3d"), true))
	for _, name := range []string{"short-tone-stereo-44k1-cbr192.mp3", "sine880-mono-11k025-cbr32.mp3", "pluck-stereo-12k-cbr32-lame.mp3"} {
		data := fuzzSeedFile(f, name, 1024)
		f.Add(data)
		if i := bytes.Index(data, []byte("Info")); i >= 0 {
			f.Add(data[i:]) // 从 Xing magic 起的 Info 头与 LAME 扩展
		}
	}
	f.Add(vbriStream(2, 2)[36:417])
	f.Fuzz(func(t *testing.T, b []byte) { withLimits(t, func() { parseTagsOnce(t, b) }) })
}

func parseTagsOnce(t *testing.T, b []byte) {
	if len(b) >= 10 {
		if size, _, err := parseID3v2Header([10]byte(b)); err == nil && (size < 10 || size >= 10+1<<28) {
			t.Fatalf("ID3v2 size %d outside syncsafe range", size)
		}
	}
	if len(b) >= 4 {
		parseFrameHeader([4]byte(b))
	}
	if _, off, err := parseXing(b); err == nil {
		if off < 8 || off > len(b) {
			t.Fatalf("LAME offset %d outside [8, %d]", off, len(b))
		}
		if _, ok := parseLAMETag(b[off:]); ok {
			infoTagCRCValid(b, off+34) // 与 readMetaFrame 相同的前置条件:LAME 扩展完整
		}
	}
	parseVBRI(b)
}

// 全部 2^21 种同步字之后的帧头取值:解析成功的帧头字段自洽,且帧长容得下
// 帧头、CRC 与 side information(帧循环据此切片)。失败只归为损坏或不支持,
// 不支持仅在没有保留值时出现。emphasis 的保留值不算在内,因为它不影响解码,
// 帧头照常解析。
func TestParseFrameHeaderAllValues(t *testing.T) {
	rates := map[mpegVersion][]int{mpeg1: {44100, 48000, 32000}, mpeg2: {22050, 24000, 16000}, mpeg25: {11025, 12000, 8000}}
	for v := 0; v < 1<<21; v++ {
		b := [4]byte{0xFF, 0xE0 | byte(v>>16), byte(v >> 8), byte(v)}
		h, err := parseFrameHeader(b)
		if err != nil {
			var u *UnsupportedError
			var c *CorruptError
			switch {
			case errors.As(err, &u):
				layer, br, sr := b[1]>>1&3, b[2]>>4, b[2]>>2&3
				if b[1]>>3&3 == 1 || layer == 0 || br == 15 || sr == 3 {
					t.Fatalf("%x: reserved field reported as unsupported (%v)", b, err)
				}
			case !errors.As(err, &c):
				t.Fatalf("%x: unclassified error %v", b, err)
			}
			continue
		}
		crc := 0
		if h.hasCRC {
			crc = 2
		}
		spf := 1152
		if h.version.lsf() {
			spf = 576
		}
		switch {
		case h.frameSize < 4+crc+h.sideInfoSize:
			t.Fatalf("%x: frameSize %d < header+CRC+side info %d", b, h.frameSize, 4+crc+h.sideInfoSize)
		case h.samplesPerFrame != spf || h.bitrateKbps <= 0:
			t.Fatalf("%x: samplesPerFrame %d bitrate %d", b, h.samplesPerFrame, h.bitrateKbps)
		case rates[h.version][h.srIdx] != h.sampleRate:
			t.Fatalf("%x: sample rate %d for version %v index %d", b, h.sampleRate, h.version, h.srIdx)
		}
	}
}

// fuzzFrameHeaders 是 FuzzFrameData 的帧头,覆盖三个版本、单/双声道、MS 与
// intensity stereo(mode extension)、有无 CRC 与高低码率。
var fuzzFrameHeaders = [][4]byte{
	mkHeader(3, 1, 1, 11, 0, 0, 1, 2, 0), // MPEG-1 192k 44.1k joint MS
	mkHeader(3, 1, 0, 9, 1, 0, 1, 3, 0),  // MPEG-1 128k 48k joint MS+IS,CRC
	mkHeader(3, 1, 1, 5, 2, 0, 3, 0, 0),  // MPEG-1 64k 32k mono
	mkHeader(3, 1, 0, 14, 0, 1, 2, 0, 0), // MPEG-1 320k 44.1k dual,CRC
	mkHeader(2, 1, 1, 8, 1, 0, 1, 1, 0),  // MPEG-2 64k 24k joint IS
	mkHeader(2, 1, 0, 4, 2, 0, 3, 0, 0),  // MPEG-2 32k 16k mono,CRC
	mkHeader(0, 1, 1, 4, 0, 0, 1, 3, 0),  // MPEG-2.5 32k 11.025k joint MS+IS
	mkHeader(0, 1, 0, 2, 2, 0, 0, 0, 0),  // MPEG-2.5 16k 8k stereo,CRC
}

// buildFrames 用 sel 选定的帧头把 body 切成至多 4 帧(不足补 0),有 CRC 时按
// 帧头第 16–31 位与 side information 写入正确的 CRC,使变异越过 CRC 校验进入
// 解码核心。sel 的最高位置位时不写 CRC(留零),使宽松模式的 CRC 不符容错可达。
func buildFrames(sel byte, body []byte) []byte {
	hb := fuzzFrameHeaders[int(sel)%len(fuzzFrameHeaders)]
	badCRC := sel&0x80 != 0
	h, err := parseFrameHeader(hb)
	if err != nil {
		panic(err)
	}
	var out []byte
	for i := 0; i < 4 && (i == 0 || len(body) > 0); i++ {
		frame := make([]byte, h.frameSize)
		copy(frame, hb[:])
		off := 4
		if h.hasCRC {
			off = 6
		}
		n := copy(frame[off:], body)
		body = body[n:]
		if h.hasCRC && !badCRC {
			c := crc16Update(crc16(frame[2:4]), frame[6:6+h.sideInfoSize])
			frame[4], frame[5] = byte(c>>8), byte(c)
		}
		out = append(out, frame...)
	}
	return out
}

func FuzzFrameData(f *testing.F) {
	pluck := fuzzSeedFile(f, "pluck-stereo-48k-cbr128-lame.mp3", 8<<10)
	sine := fuzzSeedFile(f, "sine440-stereo-44k1-cbr192.mp3", 8<<10)
	for sel := range fuzzFrameHeaders {
		f.Add(byte(sel), []byte{})
		f.Add(byte(sel), pluck[len(pluck)/2:])
		f.Add(byte(sel), sine[len(sine)/2:])
		if h, err := parseFrameHeader(fuzzFrameHeaders[sel]); err == nil && h.hasCRC {
			f.Add(byte(sel)|0x80, pluck[len(pluck)/2:])
		}
	}
	f.Fuzz(func(t *testing.T, sel byte, body []byte) {
		withLimits(t, func() { streamOnce(t, buildFrames(sel, body)) })
	})
}

func FuzzStream(f *testing.F) {
	for _, name := range []string{
		"short-tone-stereo-44k1-cbr192.mp3",
		"tone10ms-stereo-44k1-cbr128-lame.mp3",
		"pluck-stereo-8k-cbr16-lame.mp3",
	} {
		f.Add(fuzzSeedFile(f, name, 1<<20))
	}
	for _, name := range []string{
		"pluck-stereo-48k-cbr128-lame.mp3",
		"pluck-stereo-16k-cbr48-crc-lame.mp3",
		"sine880-mono-11k025-cbr32.mp3",
		"sine440-jstereo-44k1-cbr128-shine.mp3",
	} {
		f.Add(fuzzSeedFile(f, name, 3<<10))
	}
	f.Add(append(fuzzSeedFile(f, "tone10ms-stereo-44k1-cbr128-lame.mp3", 1<<20), id3v1Tag()...))
	f.Add(cat(fuzzSeedFile(f, "tone10ms-stereo-44k1-cbr128-lame.mp3", 1<<20),
		apeTag(false, [2]string{"Title", "gl3d"}), lyrics3v2("la"), tagPlus(), id3v1Tag()))
	// 流中间的标签与标签帧在严格模式下报错,在宽松模式下跳过
	tone := fuzzSeedFile(f, "tone10ms-stereo-44k1-cbr128-lame.mp3", 1<<20)
	f.Add(cat(tone, id3v2Tag(100), tone))
	f.Add(cat(tone, tone))
	f.Add(repeatFrames(mkHeader(3, 2, 1, 10, 0, 0, 0, 0, 0), 626, 3)) // Layer II
	f.Add(repeatFrames(mkHeader(3, 1, 1, 0, 0, 0, 0, 0, 0), 500, 4))  // free format
	f.Add(vbriStream(2, 2))
	for _, seed := range resyncSeeds(f) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, data []byte) { withLimits(t, func() { streamOnce(t, data) }) })
}

// resyncSeeds 返回宽松模式要跳过数据、重新同步的种子:帧之间与流尾的垃圾、中间丢了字节
// 的帧、每帧之后夹一个字节、emphasis 帧、开头无效或不完整的 ID3v2、解析不了的 Xing 首帧、
// 标签串中读不下去的标签、只有 footer 的 APEv2。各不超过 8 KB。
func resyncSeeds(f *testing.F) [][]byte {
	f.Helper()
	shine := fuzzSeedFile(f, "sine440-stereo-44k1-cbr192-shine.mp3", 8<<10)
	var starts []int
	for p := 0; p+4 <= len(shine); {
		h, err := parseFrameHeader([4]byte(shine[p:]))
		if err != nil || p+h.frameSize > len(shine) {
			break
		}
		starts = append(starts, p)
		p += h.frameSize
	}
	base := shine[:starts[8]] // 8 帧
	frame := func(k int) []byte { return base[starts[k]:starts[k+1]] }
	emphasis := func(from int) []byte {
		out := bytes.Clone(base)
		for _, s := range starts[from:8] {
			out[s+3] |= 1
		}
		return out
	}
	badInfo := make([]byte, 104) // 32 kbps 的 Info 帧,flags 声明的字段装不下
	h := mkHeader(3, 1, 1, 1, 0, 0, 0, 0, 0)
	copy(badInfo, h[:])
	copy(badInfo[36:], "Info")
	badInfo[43] = 0xF
	slack := bytes.Clone(base[:starts[2]])
	for k := 2; k < 6; k++ {
		slack = append(append(slack, frame(k)...), 0)
	}
	slack = append(slack, base[starts[6]:]...)
	seeds := [][]byte{
		cat(base[:starts[4]], noSync(300), base[starts[4]:]),
		cat(base[:starts[3]+300], base[starts[3]+350:]),
		cat(base, make([]byte, 256)),
		emphasis(2),
		emphasis(0),
		slack,
		cat([]byte{'I', 'D', '3', 4, 0, 0, 0, 0, 0, 0x80}, base),
		id3v2Tag(200)[:100],
		[]byte("ID3\x04\x00\x00\x00\x00"),
		cat(badInfo, base),
		cat(base[:starts[3]], id3v1Tag(), []byte("LYRICSBEGINla la"), base[starts[3]:]),
		cat(base[:starts[4]], noSync(100), apeTag(false, [2]string{"Title", "gl3d"}), base[starts[4]:]),
	}
	for i, seed := range seeds {
		if len(seed) > 8<<10 {
			f.Fatalf("resync seed %d is %d bytes, over 8 KB", i, len(seed))
		}
	}
	return seeds
}

// streamOnce 返回严格、宽松两种模式的结果,供调用方核对类别。
func streamOnce(t *testing.T, data []byte) [2]fuzzResult {
	var results [2]fuzzResult
	for i, opts := range [][]Option{{Strict()}, {lenient()}} {
		whole := fuzzDecode(t, bytes.NewReader(data), 4096, opts...)
		// 输入分块方式与输出缓冲大小不得改变解码结果与报告
		r := &chunkReader{data: data, rng: rand.New(rand.NewSource(int64(len(data)))), max: 1 + len(data)%97}
		if chunked := fuzzDecode(t, r, 1+len(data)%13, opts...); chunked != whole {
			t.Fatalf("mode %d: chunked decode %+v differs from whole decode %+v", i, chunked, whole)
		}
		results[i] = whole
	}
	// 宽松模式不以格式错误结束,而是把截断与损坏都记在报告里
	if lax := results[1]; lax.class == "truncated" || lax.class == "corrupt" {
		t.Fatalf("lenient decode ended with %s: %+v", lax.class, lax)
	}
	// 模式等价:严格模式成功当且仅当宽松模式的报告是干净的,此时两者的输出、计数与报告相同
	if strict, lax := results[0], results[1]; (strict.class == "ok" || lax.clean) && strict != lax {
		t.Fatalf("strict %+v and lenient %+v disagree", strict, lax)
	}
	return results
}

// tailHash 以 opts 解码 r,返回从第 from 个采样帧起到结尾的采样的哈希与个数。seek 为真
// 时用 Seek 定位到 from,否则顺序解码并略过前面的采样。解码出错时 ok 为假。
func tailHash(t *testing.T, r io.Reader, from int64, seek bool, opts ...Option) (hash uint64, count int64, ok bool) {
	t.Helper()
	ctx := context.Background()
	d, err := NewDecoder(ctx, r, opts...)
	if err != nil {
		return 0, 0, false
	}
	if seek {
		if err := d.Seek(ctx, from); err != nil {
			return 0, 0, false
		}
		if d.Position() != from {
			t.Fatalf("Position()=%d after Seek(%d)", d.Position(), from)
		}
		from = 0
	}
	skip := from * int64(d.Channels())
	hash = 14695981039346656037
	buf := make([]float64, 4096)
	for {
		n, err := d.ReadPCM(ctx, buf)
		for _, v := range buf[:n*d.Channels()] {
			if skip > 0 {
				skip--
				continue
			}
			hash = (hash ^ math.Float64bits(v)) * 1099511628211
			count++
		}
		if err == io.EOF {
			return hash, count, true
		}
		if err != nil {
			return 0, 0, false
		}
		if n == 0 {
			t.Fatal("no progress: (0, nil)")
		}
	}
}

// seekOnce 检查定位的性质。严格模式能解完的流上,定位到 pick 选出的位置之后读到结尾,
// 与顺序解码的后半段逐位相同,Length 等于顺序解码交付的采样帧数。任何输入上,随意
// 定位、读取与跟随格式变化都不 panic、不卡住、不产生 NaN,宽松模式的 Seek 与 Length 除了
// 没有音频以外不报错。
func seekOnce(t *testing.T, data []byte, pick uint64) {
	ctx := context.Background()
	if whole := fuzzDecode(t, bytes.NewReader(data), 4096, Strict()); whole.class == "ok" {
		from := int64(pick % uint64(whole.frames+1))
		wantHash, wantCount, _ := tailHash(t, bytes.NewReader(data), from, false, Strict())
		for _, opts := range [][]Option{{Strict()}, {lenient()}} {
			hash, count, ok := tailHash(t, bytes.NewReader(data), from, true, opts...)
			if !ok || hash != wantHash || count != wantCount {
				t.Fatalf("Seek(%d) of %d: ok=%v, %d values, want %d values with the samples of sequential decode", from, whole.frames, ok, count, wantCount)
			}
		}
		d, err := NewDecoder(ctx, bytes.NewReader(data), Strict())
		if err != nil {
			t.Fatal(err)
		}
		if n, err := d.Length(ctx); err != nil || n != whole.frames {
			t.Fatalf("Length=(%d, %v), sequential decode delivered %d", n, err, whole.frames)
		}
	}
	for _, opts := range [][]Option{{lenient()}, {lenient(), FollowFormat()}, {Strict(), FollowFormat()}} {
		d, err := NewDecoder(ctx, bytes.NewReader(data), opts...)
		if err != nil {
			continue
		}
		isLenient := !d.fr.strict
		buf := make([]float64, 4096)
		x := pick
		for step := 0; step < 8; step++ {
			x = x*6364136223846793005 + 1442695040888963407
			if err := d.Seek(ctx, int64(x>>33)%400000); err != nil {
				if isLenient && errClass(err) != "noaudio" {
					t.Fatalf("lenient Seek: %v", err)
				}
				break
			}
			for k := 0; k < 2; k++ {
				n, err := d.ReadPCM(ctx, buf)
				for _, v := range buf[:n*d.Channels()] {
					if math.IsNaN(v) || math.IsInf(v, 0) {
						t.Fatalf("sample is %v", v)
					}
				}
				if errors.Is(err, ErrFormatChanged) {
					continue
				}
				if err != nil {
					if c := errClass(err); isLenient && err != io.EOF && c != "noaudio" {
						t.Fatalf("lenient ReadPCM after Seek: %v", err)
					}
					break
				}
			}
		}
		if n, err := d.Length(ctx); isLenient && (err != nil || n < 0) && errClass(err) != "noaudio" {
			t.Fatalf("lenient Length=(%d, %v)", n, err)
		}
	}
}

func FuzzSeek(f *testing.F) {
	for i, name := range []string{
		"short-tone-stereo-44k1-cbr192.mp3",
		"tone10ms-stereo-44k1-cbr128-lame.mp3",
		"pluck-stereo-8k-cbr16-lame.mp3",
		"sine440-jstereo-44k1-cbr128-shine.mp3",
		"pluck-stereo-16k-cbr48-crc-lame.mp3",
	} {
		f.Add(fuzzSeedFile(f, name, 64<<10), uint64(i)*7919+3)
	}
	tone := fuzzSeedFile(f, "tone10ms-stereo-44k1-cbr128-lame.mp3", 1<<20)
	shine := fuzzSeedFile(f, "sine440-jstereo-44k1-cbr128-shine.mp3", 16<<10)
	f.Add(cat(shine, fuzzSeedFile(f, "sine880-mono-44k1-cbr96-shine.mp3", 16<<10)), uint64(12345)) // 中途换声道数
	f.Add(cat(tone, id3v2Tag(100), tone), uint64(99))
	f.Add(repeatFrames(mkHeader(3, 1, 1, 0, 0, 0, 0, 0, 0), 500, 6), uint64(4000)) // free format
	for i, seed := range resyncSeeds(f) {
		f.Add(seed, uint64(i)*104729)
	}
	f.Fuzz(func(t *testing.T, data []byte, pick uint64) { withLimits(t, func() { seekOnce(t, data, pick) }) })
}
