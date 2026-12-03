# gl3d

[English](README.en.md)

纯 Go 的 MPEG Layer III（MP3）流式解码器。支持 MPEG-1、MPEG-2 和 MPEG-2.5，只依赖标准库，MIT 许可。

## 安装

```sh
go get github.com/DiheMoe/gl3d
```

需要 Go 1.27 或更高版本。

## 用法

```go
d, err := gl3d.NewDecoder(ctx, r)
if err != nil {
	return err
}
buf := make([]float64, 4096*d.Channels())
for {
	n, err := d.ReadPCM(ctx, buf)
	if n > 0 {
		consume(buf[:n*d.Channels()])
	}
	if err == io.EOF {
		break
	}
	if err != nil {
		return err
	}
}
```

`ReadPCM` 写入交错的 `float64` 采样，满刻度为 1.0，不做限幅，返回写入的采样帧数。

### 定位与总长度

```go
err := d.Seek(ctx, p)     // 下一次 ReadPCM 从第 p 个采样帧开始
pos := d.Position()       // 下一个要交付的采样帧的序号
n, err := d.Length(ctx)   // 总采样帧数，未知时为 -1
```

位置以采样帧计，不含 gapless 裁剪掉的部分。目标在当前位置之后时，任何 `io.Reader` 都可以定位。目标在当前位置之前时，输入须是能够回退的 `io.Seeker`，否则返回 `ErrNotSeekable`。码流没有声明帧数时，`Length` 扫描到流尾，输入不能回退则返回 -1。

### 跟随格式变化

```go
d, err := gl3d.NewDecoder(ctx, r, gl3d.FollowFormat())
...
n, err := d.ReadPCM(ctx, buf)
if errors.Is(err, gl3d.ErrFormatChanged) {
	// d.SampleRate() 与 d.Channels() 已是新格式
	continue
}
```

传入 `gl3d.FollowFormat()` 后，流中途 MPEG 版本、采样率或声道数变化时，`ReadPCM` 返回一次 `ErrFormatChanged`，之后按新格式继续解码。

## 输入与解码模式

默认是宽松模式，遇到流中的异常时跳过或容错处理。传入 `gl3d.Strict()` 则把这些异常作为错误返回。

| 输入 | 宽松模式（默认） | 严格模式 |
|---|---|---|
| MPEG-1（32、44.1、48 kHz）、MPEG-2（16、22.05、24 kHz）与 MPEG-2.5（8、11.025、12 kHz）的 Layer III | 正常解码 | 正常解码 |
| 所有 Layer III 码率，支持 CBR、VBR 和 ABR，码率与 padding 可逐帧变化 | 正常解码 | 正常解码 |
| 单声道、立体声、联合立体声（MS 与 intensity stereo）和双单声道（dual channel） | 正常解码 | 正常解码 |
| 长块、短块、起始块、结束块与混合块，支持跨帧 bit reservoir | 正常解码 | 正常解码 |
| 带或不带 CRC 的帧 | 正常解码 | 正常解码 |
| 开头的 ID3v2.2、2.3 和 2.4 标签 | 跳过 | 跳过 |
| 音频之后的 ID3v1、TAG+、APEv1/v2、Lyrics3 v1/v2 和 ID3v2 标签 | 跳过并记入 `Report.TrailingTags` | 同宽松模式 |
| 首帧中的 Xing/Info 或 VBRI 头 | 读取帧数，该帧不作为音频解码 | 同宽松模式 |
| LAME 标签 | 从开头裁去编码器延迟。帧数已知时，从末尾裁去尾部填充 | 同宽松模式 |
| CRC 不匹配的 LAME 标签 | 忽略帧数与 LAME 字段，不做 gapless 裁剪 | 同宽松模式 |
| VBRI 的 delay 字段和 iTunSMPB | 忽略 | 忽略 |
| 首帧前不超过 64 KiB 的非标签数据 | 跳过 | 跳过 |
| 从中途开始的流 | main data 起点早于流开头的 granule 输出静音 | 同宽松模式 |
| 空输入、只有标签，或首帧前非标签数据不超过 64 KiB 且没有帧 | `ErrNoAudio` | `ErrNoAudio` |
| 首帧前非标签数据超过 64 KiB 仍没有帧 | `LimitError` | `LimitError` |
| free format 的 Layer III | 正常解码，至少需要两个帧 | 同宽松模式 |
| Layer I 或 Layer II | 作为首帧时返回 `UnsupportedError`，后续出现时跳过 | `UnsupportedError` |
| 非零 emphasis（包括保留值） | 照常解码，不做去加重。首帧的值记入 `Report.Emphasis` | `UnsupportedError` |
| 流中途改变 MPEG 版本、采样率或声道数，或者 free format 与表内码率的帧混在一起 | 跳过格式与首帧不同的帧。传入 `FollowFormat` 时跟随前三种变化 | `UnsupportedError`。传入 `FollowFormat` 时跟随前三种变化 |
| 帧之间或音频之后的垃圾数据，包括损坏的帧头和 ICY 元数据块 | 跳过，在下一帧或标签处恢复解码 | `CorruptError` |
| MP4、MPEG-TS、WAV 等容器格式 | 不解析，容器字节按首帧前的数据或垃圾数据处理 | 同宽松模式 |
| 帧之间的标签，包括拼接文件的 Xing/Info/VBRI 帧 | 跳过 | `CorruptError` |
| CRC 不匹配的帧 | 照常解码 | `CorruptError` |
| 非法 side information，或 `part2_3_length` 之和超出 main data 可用位数 | 丢弃该帧 | `CorruptError` |
| 损坏的 scalefactor 或 Huffman 数据 | 将该声道当前 granule 从损坏处起的谱线置零 | `CorruptError` |
| 缺字节的帧（下一帧在当前帧声明的结束位置之前开始） | 丢弃该帧，在下一帧处恢复解码 | `CorruptError` |
| 数据在帧、帧头或标签中间结束 | 丢弃不完整的部分 | `TruncatedError` |
| 实际解码帧数与 Xing/VBRI 声明的帧数不符 | 照常解码 | 在流结尾返回 `TruncatedError` |
| LAME 尾部填充长于裁去开头延迟后剩余的音频 | 不做尾部裁剪 | 不做尾部裁剪，在流结尾返回 `CorruptError` |
| 首帧中无法解析的 Xing/Info/VBRI 头 | 跳过该帧并忽略其字段 | `CorruptError` |
| 主版本号或修订号为 `0xFF`，或长度字节不是 syncsafe 的 ID3v2 头 | 当作垃圾数据处理 | `CorruptError` |
| 未知主版本或带未定义标志位的 ID3v2 头 | 按其声明的长度跳过 | `CorruptError` |
| 格式错误的 APE 或 Lyrics3 标签 | 当作垃圾数据跳过 | `CorruptError` |
| 累计超过 16 MiB 的标签 | 跳过 | `LimitError` |

严格模式报错的问题，宽松模式记入 `Decoder.Report`，`Report.Clean` 随之返回 false。宽松模式丢弃了数据而一个帧也没有解出时，返回 `ErrNoAudio`。

严格模式下，开头的标签、首帧帧头与 Xing/Info/VBRI 头里的问题由 `NewDecoder` 返回，其余由 `ReadPCM` 返回。

## 性能

### 解码速度

解码 5 分钟的 128 kbps 立体声 MP3（语料中的 `dense5min-stereo-44k1-cbr128-lame.mp3`），速度以实时的倍数计：

| 解码器 | 语言 | SIMD | Ryzen AI 9 HX 370 | Ryzen 9 9950X3D | Apple M4 |
|---|---|---|---|---|---|
| gl3d | Go | 无 | 1660× | 2110× | 2410× |
| korandiz/mpa v1.0.0 | Go | 无 | 480× | 600× | 540× |
| hajimehoshi/go-mp3 v0.3.4 | Go | 无 | 130× | 170× | 160× |
| minimp3 48e3a08 | C | x86 SSE，Arm NEON | 2190× | 2720× | 3740× |
| minimp3 48e3a08 | C | 关闭（`-DMINIMP3_NO_SIMD`） | 1520× | 1790× | 2630× |
| mpg123 1.33.7 | C | x86 AVX，Arm NEON64 解码器 | 2160× | 2630× | 2840× |
| mpg123 1.33.7 | C | 关闭（generic 解码器） | 1230× | 1630× | 2560× |
| FFmpeg 9.1（mp3float） | C | 按 CPU 选择 | 2720× | 3040× | 2630× |
| FFmpeg 9.1（mp3float） | C | 关闭（`av_force_cpu_flags(0)`） | 1960× | 1860× | 1970× |

go-mp3 只能输出 16 位整数，其余解码器都输出浮点采样。输入预先读入内存，只计解码时间，五轮取中位数。Go 为 1.27.4，`GOMAXPROCS=1`。C 解码器都从源码编译。

| CPU | 系统 | C 编译器与选项 | 固定核心 |
|---|---|---|---|
| Ryzen AI 9 HX 370 | CachyOS | GCC 16，`-O3 -march=x86-64` | Zen 5 核心的一个逻辑核 |
| Ryzen 9 9950X3D | Debian 12（Windows 11 的 WSL2） | GCC 12，`-O3 -march=x86-64` | WSL2 虚拟机的一个逻辑核 |
| Apple M4 | macOS 26.5 | Apple clang 21，`-O3` | 不固定 |

### 内存

用三个 Go 解码器分别解码上面的文件，从创建输入到解码结束在堆上分配的内存：

| 解码器 | 分配的字节数 | 分配次数 |
|---|---|---|
| gl3d | 75 KiB | 4 |
| korandiz/mpa v1.0.0 | 228 KiB | 11,489 |
| hajimehoshi/go-mp3 v0.3.4 | 613 MiB | 1,581,377 |

gl3d 解码过程中不分配内存。

## 许可证

MIT。见 [LICENSE.txt](LICENSE.txt)。
