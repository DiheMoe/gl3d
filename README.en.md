# gl3d

[中文](README.md)

Pure-Go MPEG Layer III (MP3) decoder — MPEG-1, MPEG-2 and MPEG-2.5, streaming, standard library only, MIT licensed.

## Installation

```sh
go get github.com/DiheMoe/gl3d
```

Requires Go 1.27 or later.

## Usage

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

`ReadPCM` writes interleaved `float64` samples at full scale 1.0, without clipping, and returns the number of sample frames it wrote. The part of the buffer after the delivered sample frames may be overwritten. `SampleRate` and `Channels` give the output sample rate and channel count.

### Seeking and length

```go
err := d.Seek(ctx, p)     // the next ReadPCM starts at sample frame p
pos := d.Position()       // index of the next sample frame to be delivered
n, err := d.Length(ctx)   // total sample frames, -1 when unknown
```

Positions count sample frames and exclude what gapless trimming removes. Seeking forward works on any `io.Reader`. Seeking backward needs an `io.Seeker` that can seek, otherwise `Seek` returns `ErrNotSeekable`. When the stream does not declare its frame count, `Length` scans to the end, and returns -1 if the input cannot seek.

### Following format changes

```go
d, err := gl3d.NewDecoder(ctx, r, gl3d.FollowFormat())
...
n, err := d.ReadPCM(ctx, buf)
if errors.Is(err, gl3d.ErrFormatChanged) {
	// d.SampleRate() and d.Channels() now report the new format
	continue
}
```

With `gl3d.FollowFormat()`, when the MPEG version, sample rate or channel count changes in the middle of the stream, `ReadPCM` returns `ErrFormatChanged` once and then continues in the new format.

## Input and decoding modes

Decoding is lenient by default and skips or conceals problems in the stream. With `gl3d.Strict()` they are returned as errors.

| Input | Lenient (default) | Strict |
|---|---|---|
| Layer III of MPEG-1 (32, 44.1, 48 kHz), MPEG-2 (16, 22.05, 24 kHz) and MPEG-2.5 (8, 11.025, 12 kHz) | Decoded | Decoded |
| All Layer III bit rates. CBR, VBR and ABR. Bit rate and padding may change from frame to frame | Decoded | Decoded |
| Mono, stereo, joint stereo (MS and intensity) and dual channel | Decoded | Decoded |
| Long, short, start, stop and mixed blocks. Bit reservoir across frames | Decoded | Decoded |
| Frames with or without CRC | Decoded | Decoded |
| ID3v2.2, 2.3 and 2.4 tags at the start | Skipped | Skipped |
| ID3v1, TAG+, APEv1/v2, Lyrics3 v1/v2 and ID3v2 tags after the audio | Skipped and listed in `Report.TrailingTags` | Same |
| Xing/Info or VBRI header in the first frame | Frame count read. The frame is not decoded as audio | Same |
| LAME tag | Encoder delay trimmed from the start. Padding trimmed from the end when the frame count is known | Same |
| LAME tag whose CRC does not match | Frame count and LAME fields ignored, no gapless trimming | Same |
| VBRI delay field and iTunSMPB | Ignored | Ignored |
| Up to 64 KiB of non-tag data before the first frame | Skipped | Skipped |
| Stream starting mid-way | Granules whose main data begins before the start are output as silence | Same |
| Empty input, only tags, or up to 64 KiB of other data and no frame | `ErrNoAudio` | `ErrNoAudio` |
| More than 64 KiB of non-tag data before the first frame | `LimitError` | `LimitError` |
| Free format Layer III | Decoded, at least two frames needed | Same |
| Layer I or Layer II | `UnsupportedError` when the first frame is one. Later frames skipped | `UnsupportedError` |
| Non-zero emphasis, including the reserved value | Decoded without de-emphasis. The first frame's value is in `Report.Emphasis` | `UnsupportedError` |
| Change of MPEG version, sample rate or channel count mid-stream, or free format frames mixed with table bit rate frames | Frames whose format differs from the first frame skipped. With `FollowFormat` the first three kinds of change are followed | `UnsupportedError`. With `FollowFormat` the first three kinds of change are followed |
| Junk between frames or after the audio, including damaged frame headers and ICY metadata blocks | Skipped. Decoding resumes at the next frame or tag | `CorruptError` |
| MP4, MPEG-TS, WAV and other containers | Not parsed. Container bytes are handled as data before the first frame or as junk | Same |
| Tags between frames, including the Xing/Info/VBRI frames of concatenated files | Skipped | `CorruptError` |
| Frame whose CRC does not match | Decoded anyway | `CorruptError` |
| Invalid side information, or `part2_3_length` adding up to more bits than the main data holds | Frame dropped | `CorruptError` |
| Damaged scalefactor or Huffman data | Spectral lines from the damage onwards zeroed in that granule and channel | `CorruptError` |
| Frame with bytes missing, so that the next frame starts before its declared end | Frame dropped. Decoding resumes at the next frame | `CorruptError` |
| Data ending inside a frame, a frame header or a tag | Incomplete part dropped | `TruncatedError` |
| Decoded frame count different from the Xing/VBRI frame count | Decoded as usual | `TruncatedError` at the end |
| LAME padding longer than the audio left after the start trim | No end trim | No end trim, `CorruptError` at the end |
| Malformed Xing/Info/VBRI header in the first frame | Frame skipped and its fields ignored | `CorruptError` |
| ID3v2 header whose version or revision byte is 0xFF, or whose size is not syncsafe | Treated as junk | `CorruptError` |
| ID3v2 header with an unknown major version or undefined flags | Tag skipped by its size | `CorruptError` |
| Malformed APE or Lyrics3 tag | Skipped as junk | `CorruptError` |
| Tags larger than 16 MiB in total | Skipped | `LimitError` |

Problems that strict mode returns as errors are recorded in `Decoder.Report` in lenient mode, and `Report.Clean` then returns false. Lenient mode returns `ErrNoAudio` when it has dropped data and decoded no frame.

In strict mode, problems in the leading tags, the first frame header and the Xing/Info/VBRI header are returned by `NewDecoder`, the rest by `ReadPCM`.

## License

MIT. See [LICENSE.txt](LICENSE.txt).
