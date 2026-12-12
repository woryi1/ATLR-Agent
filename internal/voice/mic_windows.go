//go:build windows

package voice

// winmm waveIn capture (16 kHz / 16-bit / mono). Pure Go: NewLazySystemDLL plus
// CALLBACK_EVENT with eight rotating buffers, so no cgo and no third-party
// audio dependency.
//
// The ASR gateway wants 16 kHz, but many real devices — interactive whiteboards
// and USB microphone arrays in particular — only expose 48 kHz or 44.1 kHz.
// Opening WAVE_MAPPER at 16 kHz then fails with WAVERR_BADFORMAT (32) and voice
// input looks broken on a machine whose microphone is fine. So the device is
// opened at the first rate it accepts and resampled to 16 kHz in software.

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	sampleRate    = 16000
	bitsPerSample = 16
	channels      = 1
	bufCount      = 8
)

// captureRates is the order the default device is tried at: the ASR's native
// rate first, then the two rates consumer/whiteboard drivers actually expose.
// A non-16k capture is resampled; refusing to record is never the better answer.
var captureRates = []uint32{16000, 48000, 44100}

// captureBlockMillis is how much audio each waveIn buffer holds; 100 ms keeps
// the interim transcript responsive without a flood of tiny callbacks.
const captureBlockMillis = 100

var (
	winmm                     = windows.NewLazySystemDLL("winmm.dll")
	procWaveInOpen            = winmm.NewProc("waveInOpen")
	procWaveInStart           = winmm.NewProc("waveInStart")
	procWaveInStop            = winmm.NewProc("waveInStop")
	procWaveInReset           = winmm.NewProc("waveInReset")
	procWaveInClose           = winmm.NewProc("waveInClose")
	procWaveInPrepareHeader   = winmm.NewProc("waveInPrepareHeader")
	procWaveInUnprepareHeader = winmm.NewProc("waveInUnprepareHeader")
	procWaveInAddBuffer       = winmm.NewProc("waveInAddBuffer")
	procWaveInGetNumDevs      = winmm.NewProc("waveInGetNumDevs")
)

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	CbSize         uint16
}

type waveHdr struct {
	Data          uintptr
	BufferLength  uint32
	BytesRecorded uint32
	User          uintptr
	Flags         uint32
	Loops         uint32
	Next          uintptr
	Reserved      uintptr
}

const (
	waveMapper    = ^uint32(0) // WAVE_MAPPER
	callbackEvent = 0x50000    // CALLBACK_EVENT
	hdrDone       = 1          // WHDR_DONE
	mmsysNoError  = 0
)

// Mic is one recording session on the default input device.
type Mic struct {
	device   uintptr
	event    windows.Handle
	headers  []waveHdr
	buffers  [][]byte
	stopped  bool
	nextRead int
	rate     uint32 // rate the device was opened at
	resample *resampler
}

// StartMic opens the default microphone and starts capturing, falling back to
// the device's own rate when it refuses 16 kHz.
func StartMic() (*Mic, error) {
	deviceCount, _, _ := procWaveInGetNumDevs.Call()
	var lastCode uintptr
	for _, rate := range captureRates {
		m, code, err := startMicAt(rate)
		if err == nil {
			slog.Info("voice: microphone opened",
				"device_rate", rate, "resampled", rate != sampleRate,
				"devices", deviceCount)
			return m, nil
		}
		lastCode = code
	}
	return nil, fmt.Errorf(
		"could not open the default microphone at 16k/48k/44.1 kHz (winmm error %d, %d device(s) present) — check microphone access",
		lastCode, deviceCount)
}

// startMicAt opens WAVE_MAPPER at one rate. It also returns the raw winmm code
// so StartMic can report the LAST failure rather than a generic message.
func startMicAt(rate uint32) (*Mic, uintptr, error) {
	event, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		return nil, 0, err
	}
	format := waveFormatEx{
		FormatTag:      1, // PCM
		Channels:       channels,
		SamplesPerSec:  rate,
		AvgBytesPerSec: rate * channels * bitsPerSample / 8,
		BlockAlign:     channels * bitsPerSample / 8,
		BitsPerSample:  bitsPerSample,
	}
	m := &Mic{event: event, rate: rate}
	if rate != sampleRate {
		m.resample = newResampler(rate)
	}
	var device uintptr
	ret, _, _ := procWaveInOpen.Call(
		uintptr(unsafe.Pointer(&device)),
		uintptr(waveMapper),
		uintptr(unsafe.Pointer(&format)),
		uintptr(event), 0, callbackEvent)
	if ret != mmsysNoError {
		windows.CloseHandle(event)
		return nil, ret, fmt.Errorf("waveInOpen(%d Hz) failed (mmsys error %d)", rate, ret)
	}
	m.device = device
	// One block of PCM at the device rate, sized in whole samples.
	bufBytes := int(rate) * int(channels) * bitsPerSample / 8 * captureBlockMillis / 1000
	for i := 0; i < bufCount; i++ {
		buf := make([]byte, bufBytes)
		hdr := waveHdr{Data: uintptr(unsafe.Pointer(&buf[0])), BufferLength: uint32(bufBytes)}
		ret, _, _ := procWaveInPrepareHeader.Call(device, uintptr(unsafe.Pointer(&hdr)), unsafe.Sizeof(hdr))
		if ret != mmsysNoError {
			m.cleanup()
			return nil, ret, errors.New("waveInPrepareHeader failed")
		}
		m.buffers = append(m.buffers, buf)
		m.headers = append(m.headers, hdr)
		procWaveInAddBuffer.Call(device, uintptr(unsafe.Pointer(&m.headers[i])), unsafe.Sizeof(hdr))
	}
	if ret, _, _ := procWaveInStart.Call(device); ret != mmsysNoError {
		m.cleanup()
		return nil, ret, errors.New("waveInStart failed")
	}
	// Keep the header array on the Go heap for as long as winmm holds pointers
	// into it.
	runtime.KeepAlive(m.headers)
	return m, 0, nil
}

// Read blocks until the next ~100 ms PCM block is ready, always returning
// 16 kHz / 16-bit / mono.
func (m *Mic) Read() ([]byte, error) {
	for {
		if m.stopped {
			return nil, errors.New("voice: recording stopped")
		}
		windows.WaitForSingleObject(m.event, windows.INFINITE)
		for i := 0; i < bufCount; i++ {
			idx := (m.nextRead + i) % bufCount
			hdr := &m.headers[idx]
			if hdr.Flags&hdrDone != 0 {
				m.nextRead = (idx + 1) % bufCount
				// Copy before re-arming the buffer: winmm starts overwriting it
				// the moment it is handed back.
				raw := make([]byte, hdr.BytesRecorded)
				copy(raw, m.buffers[idx][:hdr.BytesRecorded])
				hdr.Flags &^= hdrDone
				hdr.BytesRecorded = 0
				procWaveInAddBuffer.Call(m.device, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(*hdr))
				if m.resample != nil {
					return m.resample.pcm16(raw), nil
				}
				return raw, nil
			}
		}
	}
}

// Stop stops capturing and releases the device.
func (m *Mic) Stop() {
	if m.stopped {
		return
	}
	m.stopped = true
	windows.SetEvent(m.event) // unblock a pending Read
	procWaveInStop.Call(m.device)
	procWaveInReset.Call(m.device)
	m.cleanup()
}

func (m *Mic) cleanup() {
	for i := range m.headers {
		procWaveInUnprepareHeader.Call(m.device, uintptr(unsafe.Pointer(&m.headers[i])), unsafe.Sizeof(m.headers[i]))
	}
	procWaveInClose.Call(m.device)
	windows.CloseHandle(m.event)
}

// resampler converts the device's PCM stream to 16 kHz with linear
// interpolation. The fractional read position and the unconsumed tail carry
// across blocks, so concatenated output has no discontinuity at buffer edges.
type resampler struct {
	step  float64 // input samples per output sample
	pos   float64 // fractional position inside carry
	carry []int16
}

func newResampler(inRate uint32) *resampler {
	return &resampler{step: float64(inRate) / float64(sampleRate)}
}

// pcm16 converts one little-endian 16-bit block to 16 kHz PCM.
func (r *resampler) pcm16(raw []byte) []byte {
	samples := len(raw) / 2
	block := make([]int16, samples)
	for i := 0; i < samples; i++ {
		block[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
	}
	out := r.process(block)
	buf := make([]byte, len(out)*2)
	for i, s := range out {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(s))
	}
	return buf
}

func (r *resampler) process(block []int16) []int16 {
	if len(block) == 0 {
		return nil
	}
	data := append(r.carry, block...)
	out := make([]int16, 0, int(float64(len(data))/r.step)+2)
	pos := r.pos
	for {
		i := int(pos)
		if i+1 >= len(data) {
			break
		}
		frac := pos - float64(i)
		value := float64(data[i])*(1-frac) + float64(data[i+1])*frac
		out = append(out, int16(value))
		pos += r.step
	}
	keep := int(pos)
	if keep > len(data) {
		keep = len(data)
	}
	r.carry = append([]int16(nil), data[keep:]...)
	r.pos = pos - float64(keep)
	return out
}
