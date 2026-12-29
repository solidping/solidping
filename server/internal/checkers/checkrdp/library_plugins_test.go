package checkrdp

import (
	"bytes"
	"encoding/binary"
	"net"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
	grdp "github.com/fclairamb/solidping/server/third_party/grdp"
	"github.com/fclairamb/solidping/server/third_party/grdp/core"
	"github.com/fclairamb/solidping/server/third_party/grdp/plugin/cliprdr"
	"github.com/fclairamb/solidping/server/third_party/grdp/plugin/drdynvc"
	"github.com/fclairamb/solidping/server/third_party/grdp/plugin/rail"
	"github.com/fclairamb/solidping/server/third_party/grdp/plugin/rdpedisp"
	"github.com/fclairamb/solidping/server/third_party/grdp/plugin/rdpgfx"
	"github.com/fclairamb/solidping/server/third_party/grdp/plugin/rdpsnd"
)

// The virtual channels of the vendored RDP library, whose packets and sizes are
// the server's too (spec 2026-12-29-02).

// Commands of the graphics channel.
const (
	gfxWireToSurface  = 0x01
	gfxSolidFill      = 0x04
	gfxSurfaceToSelf  = 0x05
	gfxSurfaceToCache = 0x06
	gfxCacheToSurface = 0x07
	gfxCreateSurface  = 0x09
	gfxEndFrame       = 0x0c
	gfxMapSurface     = 0x0f
)

// Far above what the packets of a test need, and far under what they announce.
const (
	allocationLimit       = 512 << 20
	packetAllocationLimit = 64 << 20
)

// sentPackets takes what a channel sends.
type sentPackets struct{ count atomic.Int32 }

func (s *sentPackets) SendToChannel(_ string, data []byte) (int, error) {
	s.count.Add(1)

	return len(data), nil
}

// requireAllocates runs fn and bounds what it allocates. The caller must not be
// parallel: the count is the whole process's.
func requireAllocates(t *testing.T, limit uint64, fn func()) {
	t.Helper()

	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	require.Less(t, after.TotalAlloc-before.TotalAlloc, limit)
}

// pluginPackets are the packets of a channel whose header is its message type,
// flags when it has some, and a length: whole, cut anywhere, and announcing
// more than there is.
func pluginPackets(kind uint16, header int) [][]byte {
	packets := make([][]byte, 0, 32)

	for _, size := range []int{0, 1, 2, 4, 7, 11, 12, 20, 36, 40} {
		for _, announced := range []uint32{0, uint32(size), 0x7fffffff, 0xffffffff} {
			for _, filler := range []byte{0, 1, 0xff} {
				packet := binary.LittleEndian.AppendUint16(nil, kind)

				if header == 8 {
					packet = append(packet, 1, 0) // Response OK.
					packet = binary.LittleEndian.AppendUint32(packet, announced)
				} else {
					packet = binary.LittleEndian.AppendUint16(packet, uint16(announced))
				}

				packets = append(packets, append(packet, bytes.Repeat([]byte{filler}, size)...))
			}
		}
	}

	return packets
}

//nolint:paralleltest // See requireAllocates.
func TestLibraryPluginPackets(t *testing.T) {
	type channel interface {
		Process(data []byte)
		Sender(sender core.ChannelSender)
	}

	const lastClipboardKind = 0x0b

	kinds := make([]uint16, 0, 16)
	for kind := range uint16(lastClipboardKind + 1) {
		kinds = append(kinds, kind)
	}

	// The audio ones, the result of a remote program, then the dynamic
	// channels', which hold theirs in the high bits.
	others := append(slices.Clone(kinds), 0x0d, 0x20, 0x21, 0x31, 0x32, 0x3a, 0x41, 0x50, 0x80)

	channels := map[string]struct {
		open   func() channel
		header int
		kinds  []uint16
	}{
		"clipboard": {func() channel { return cliprdr.NewHandler(nil, nil) }, 8, kinds},
		// Not registered by the client, but part of the library.
		"clipboard client": {func() channel { return cliprdr.NewCliprdrClient() }, 8, kinds},
		"remote programs":  {func() channel { return rail.NewClient() }, 4, others},
		"audio":            {func() channel { return rdpsnd.NewHandler(nil) }, 4, others},
		"dynamic channels": {func() channel { return dynamicChannels() }, 4, others},
	}

	for name, tt := range channels {
		t.Run(name, func(t *testing.T) {
			for _, kind := range tt.kinds {
				for _, packet := range pluginPackets(kind, tt.header) {
					requireAllocates(t, packetAllocationLimit, func() {
						for _, cut := range []int{0, 1, 3, 5, 7, len(packet)} {
							opened := tt.open()
							opened.Sender(&sentPackets{})
							opened.Process(packet[:min(cut, len(packet))])
							// Again, in the state the first one left.
							opened.Process(packet)
						}
					})
				}
			}
		})
	}

	display := rdpedisp.NewHandler(800, 600)
	for size := range 24 {
		display.Process(bytes.Repeat([]byte{5, 0, 0, 0}, 6)[:size])
	}
}

// dynamicChannels has one channel open, with the id 1.
func dynamicChannels() *drdynvc.DvcClient {
	client := drdynvc.NewDvcClient()
	client.RegisterHandler("acme", rdpedisp.NewHandler(0, 0))
	client.Sender(&sentPackets{})
	client.Process([]byte("\x10\x01acme\x00"))

	return client
}

// The clipboard text still arrives, and an honest length still cuts.
func TestLibraryClipboardText(t *testing.T) {
	t.Parallel()

	var got string

	handler := cliprdr.NewHandler(func(text string) { got = text }, nil)
	handler.Process([]byte("\x05\x00\x01\x00\x04\x00\x00\x00h\x00i\x00!\x00"))
	require.Equal(t, "hi", got)

	handler.Process([]byte("\x05\x00\x01\x00\xff\xff\xff\xffh\x00o\x00"))
	require.Equal(t, "ho", got, "no more than what was sent")

	// General capabilities, whole: the client announces its formats by the
	// server's rules once the monitor is ready.
	sent := &sentPackets{}
	handler.Sender(sent)
	handler.Process([]byte("\x07\x00\x00\x00\x10\x00\x00\x00\x01\x00\x00\x00\x01\x00\x0c\x00\x02\x00\x00\x00\x02\x00\x00\x00"))
	handler.Process([]byte{1, 0, 0, 0, 0, 0, 0, 0})
	require.Equal(t, int32(2), sent.count.Load())
}

// gfxPacket frames a command of the graphics channel.
func gfxPacket(command uint16, body []byte) []byte {
	out := binary.LittleEndian.AppendUint16(nil, command)
	out = append(out, 0, 0)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(body)+8))

	return append(out, body...)
}

func words(values ...uint16) []byte {
	var out []byte
	for _, value := range values {
		out = binary.LittleEndian.AppendUint16(out, value)
	}

	return out
}

// uncompressed wraps commands in a segment that is not compressed.
func uncompressed(commands ...[]byte) []byte {
	return append([]byte{0xe0, 0x04}, bytes.Join(commands, nil)...)
}

// wireToSurface is a bitmap of a codec for the surface 1.
func wireToSurface(codec, width, height uint16, bitmap []byte) []byte {
	body := append(words(1, codec), 0x20)
	body = append(body, words(0, 0, width, height)...)
	body = binary.LittleEndian.AppendUint32(body, uint32(len(bitmap)))

	return gfxPacket(gfxWireToSurface, append(body, bitmap...))
}

// openSurface makes the 64x64 surface 1, shown at the origin.
func openSurface() []byte {
	return append(
		gfxPacket(gfxCreateSurface, append(words(1, 64, 64), 0x20)),
		gfxPacket(gfxMapSurface, words(1, 0, 0, 0, 0, 0))...)
}

// clearCodec is a ClearCodec bitmap made of its three layers.
func clearCodec(residual, bands, subcodecs []byte) []byte {
	out := []byte{0, 0}
	for _, layer := range [][]byte{residual, bands, subcodecs} {
		out = binary.LittleEndian.AppendUint32(out, uint32(len(layer)))
	}

	return append(append(append(out, residual...), bands...), subcodecs...)
}

// longMatch is a compressed segment of one match: a byte back, and a length of
// 32 GiB.
func longMatch() []byte {
	bits := "10001" + "00001" + strings.Repeat("1", 34) + "0" + strings.Repeat("0", 35)
	for len(bits)%8 != 0 {
		bits += "0"
	}

	var out []byte

	for ; bits != ""; bits = bits[8:] {
		value := byte(0)
		for _, bit := range bits[:8] {
			value = value<<1 | byte(bit-'0')
		}

		out = append(out, value)
	}

	return append(out, 0) // No padding.
}

// The sizes of the graphics channel: what a packet of a few bytes announces is
// not allocated, and the packets that follow are still handled.
//
//nolint:paralleltest // See requireAllocates.
func TestLibraryGraphicsSizes(t *testing.T) {
	const (
		huge                  = 0xffff
		codecNone, codecClear = 0x00, 0x08
		codecPlanar           = 0x04
	)

	multipart := binary.LittleEndian.AppendUint32([]byte{0xe1, 1, 0}, 0xffffffff)
	nsCodec := append(words(0, 0, huge, huge, 24, 0), 1)
	nsCodec = append(nsCodec, make([]byte, 24)...)

	tests := map[string][]byte{
		"empty":                    {},
		"no segment":               {0xe0},
		"unknown descriptor":       {0x12},
		"multipart without a size": {0xe1, 1, 0},
		"multipart of 4 GiB":       multipart,
		"multipart, cut segment":   append(append([]byte{}, multipart...), 0xff, 0xff, 0xff, 0xff, 1),
		"match of 32 GiB":          append([]byte{0xe0, 0x24}, longMatch()...),
		"command longer than sent": uncompressed([]byte{gfxCreateSurface, 0, 0, 0, 0xff, 0xff, 0xff, 0xff}),
		"command without a body":   uncompressed(gfxPacket(gfxCreateSurface, nil), gfxPacket(gfxWireToSurface, nil)),
		"surface":                  uncompressed(gfxPacket(gfxCreateSurface, append(words(2, huge, huge), 0x20))),
		"bitmap":                   uncompressed(wireToSurface(codecNone, huge, huge, []byte{1})),
		"planar bitmap":            uncompressed(wireToSurface(codecPlanar, huge, huge, []byte{0x30, 1})),
		"solid fill":               uncompressed(gfxPacket(gfxSolidFill, words(1, 0, 0, 1, 0, 0, huge, huge))),
		"copy":                     uncompressed(gfxPacket(gfxSurfaceToSelf, words(1, 1, 0, 0, huge, huge, 1, 0, 0))),
		"cache": uncompressed(
			gfxPacket(gfxSurfaceToCache, words(1, 0, 0, 0, 0, 1, 0, 0, huge, huge))),
		"sub-bitmap": uncompressed(wireToSurface(codecClear, 64, 64, clearCodec(nil, nil, nsCodec))),
		"band": uncompressed(wireToSurface(codecClear, 64, 64, clearCodec(nil,
			append(append(words(0, huge, 0, huge), 0, 0, 0), bytes.Repeat([]byte{0, 0x80}, 20_000)...), nil))),
	}

	for name, packet := range tests {
		t.Run(name, func(t *testing.T) {
			acks := make(chan struct{}, 1)
			failed := make(chan error, 1)
			handler := rdpgfx.NewGfxHandler(func([]rdpgfx.BitmapUpdate) {})
			handler.SetPanicCallback(func(err error) { failed <- err })
			handler.SetSendFunc(func([]byte) { acks <- struct{}{} })
			defer handler.Close()

			requireAllocates(t, allocationLimit, func() {
				handler.Process(uncompressed(openSurface()))
				handler.Process(packet)
				handler.Process(uncompressed(gfxPacket(gfxEndFrame, make([]byte, 4))))

				select {
				case <-acks:
				case err := <-failed:
					require.NoError(t, err)
				case <-time.After(20 * time.Second):
					require.Fail(t, "the end of the frame was not acknowledged")
				}
			})
		})
	}
}

// A packet that names a large area many times does not hold every copy at once.
func TestLibraryGraphicsBatches(t *testing.T) {
	t.Parallel()

	const (
		side, copies = 2000, 20
		largest      = 64 << 20
	)

	var (
		most, total int
		done        = make(chan struct{}, 1)
	)

	handler := rdpgfx.NewGfxHandler(func(list []rdpgfx.BitmapUpdate) {
		size := 0
		for _, update := range list {
			size += len(update.Data)
		}

		total += len(list)
		most = max(most, size)
	})
	t.Cleanup(handler.Close)
	handler.SetSendFunc(func([]byte) { done <- struct{}{} })
	handler.Process(uncompressed(openSurface(),
		gfxPacket(gfxSurfaceToCache, words(1, 0, 0, 0, 0, 1, 0, 0, side, side)),
		gfxPacket(gfxCacheToSurface, append(words(1, 1, copies), make([]byte, 4*copies)...)),
		gfxPacket(gfxEndFrame, make([]byte, 4))))

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		require.Fail(t, "the end of the frame was not acknowledged")
	}

	require.Equal(t, copies, total)
	require.LessOrEqual(t, most, largest)
}

// Whole segments and bitmaps still come out as they are.
func TestLibraryGraphicsBitmap(t *testing.T) {
	t.Parallel()

	updates := make(chan []byte, 8)
	handler := rdpgfx.NewGfxHandler(func(list []rdpgfx.BitmapUpdate) {
		for _, update := range list {
			updates <- bytes.Clone(update.Data)
		}
	})
	t.Cleanup(handler.Close)

	pixels := []byte{10, 20, 30, 255, 40, 50, 60, 255}
	commands := append(openSurface(), wireToSurface(0, 2, 1, pixels)...)
	commands = append(commands, gfxPacket(gfxSolidFill,
		append([]byte{1, 0, 1, 2, 3, 0, 2, 0}, words(0, 0, 1, 1, 0, 0, 1, 1)...))...)

	// In two segments, with the announced size of the whole.
	packet := append([]byte{0xe1, 2, 0}, binary.LittleEndian.AppendUint32(nil, uint32(len(commands)))...)

	for _, part := range [][]byte{commands[:20], commands[20:]} {
		packet = binary.LittleEndian.AppendUint32(packet, uint32(len(part)+1))
		packet = append(append(packet, 0x04), part...)
	}

	handler.Process(packet)

	for _, want := range [][]byte{pixels, {1, 2, 3, 255}, {1, 2, 3, 255}} {
		select {
		case got := <-updates:
			require.Equal(t, want, got)
		case <-time.After(10 * time.Second):
			require.Fail(t, "no bitmap")
		}
	}
}

// A panic in a goroutine of the graphics channel ends the session with its
// error: neither loop starts again as if nothing had happened.
func TestLibraryGraphicsPanics(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		onBitmap func([]rdpgfx.BitmapUpdate)
		onSend   func([]byte)
	}{
		"graphics decoder: acme paint bug": {
			func([]rdpgfx.BitmapUpdate) { panic("acme paint bug") }, func([]byte) {},
		},
		"graphics writer: acme send bug": {
			func([]rdpgfx.BitmapUpdate) {}, func([]byte) { panic("acme send bug") },
		},
	}

	for want, tt := range tests {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			layer, _, failed := stack(t)
			handler := rdpgfx.NewGfxHandler(tt.onBitmap)
			handler.SetPanicCallback(layer.Fail)
			handler.SetSendFunc(tt.onSend)
			defer handler.Close()

			handler.Process(uncompressed(openSurface(), wireToSurface(0, 1, 1, make([]byte, 4)),
				gfxPacket(gfxEndFrame, make([]byte, 4))))
			requireFailure(t, failed, "invalid data from the server: "+want)
		})
	}

	// Without a callback it is only logged.
	handler := rdpgfx.NewGfxHandler(func([]rdpgfx.BitmapUpdate) { panic("acme paint bug") })
	handler.Process(uncompressed(openSurface(), wireToSurface(0, 1, 1, make([]byte, 4))))
	handler.Close()
}

// What panics in a dynamic channel is not swallowed on the way to the read loop,
// which makes it the error event.
func TestLibraryChannelPanicsReachTheReadLoop(t *testing.T) {
	t.Parallel()

	client := drdynvc.NewDvcClient()
	client.RegisterHandler("acme", panickingChannel{})
	client.Sender(&sentPackets{})
	client.Process([]byte("\x10\x01acme\x00"))

	require.PanicsWithValue(t, "acme channel bug", func() { client.Process([]byte{0x30, 1, 0}) })
	require.PanicsWithValue(t, "acme channel bug", func() { client.Process([]byte{0x20, 1, 1, 0}) })
}

type panickingChannel struct{}

func (panickingChannel) Process([]byte) { panic("acme channel bug") }

// A listener that panics on the error it is given does not end the process.
func TestLibraryRecover(t *testing.T) {
	t.Parallel()

	var got error

	done := make(chan struct{})

	core.AfterFunc(time.Millisecond, "timer", func(err error) {
		defer close(done)

		got = err

		panic("acme listener bug")
	}, func() { panic("acme timer bug") })

	<-done
	require.ErrorContains(t, got, "invalid data from the server: timer: acme timer bug")
}

// panickingConn panics on the next write once it is armed.
type panickingConn struct {
	net.Conn

	armed atomic.Bool
}

func (c *panickingConn) Write(data []byte) (int, error) {
	if c.armed.CompareAndSwap(true, false) {
		panic("acme write bug")
	}

	return c.Conn.Write(data)
}

// The coalesced mouse events leave from a timer, which has its own goroutine.
func TestLibraryMouseTimersRecover(t *testing.T) {
	t.Parallel()

	tests := map[string]func(*grdp.RdpClient, int){
		"mouse move":  func(client *grdp.RdpClient, step int) { client.MouseMove(step, step) },
		"mouse wheel": func(client *grdp.RdpClient, _ int) { client.MouseWheel(1) },
	}

	for name, send := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var conn *panickingConn

			port := isolationtest.Listen(t, (&isolationtest.RDP{}).Serve(t))
			client := grdp.NewRdpClient("rdp.acme.com:3389", 800, 600, func(string) (net.Conn, error) {
				raw, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
				conn = &panickingConn{Conn: raw}

				return conn, err
			})
			defer client.Close()

			failed := make(chan error, 4)
			client.OnError(func(err error) { failed <- err })
			require.NoError(t, client.Login("", "acme", "secret"))

			// The first of a burst is sent at once, the next by the timer. On a
			// slow machine it may be gone before the connection is armed.
			for range 50 {
				send(client, 1)
				send(client, 2)
				conn.armed.Store(true)

				select {
				case err := <-failed:
					require.ErrorContains(t, err, "invalid data from the server: "+name+": acme write bug")

					return
				case <-time.After(200 * time.Millisecond):
					conn.armed.Store(false)
				}
			}

			require.Fail(t, "no error event")
		})
	}
}
