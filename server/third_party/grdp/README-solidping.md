# SolidPing patches to the vendored grdp fork

This directory is a vendored fork of `github.com/nakagami/grdp` v0.9.11
(GPL-3.0 — compatible with SolidPing's AGPL-3.0; the license file is kept at
`LICENSE`). The fork exists for three reasons:

1. **No cgo, ever.** The upstream ffmpeg H.264 decoder plugin
   (`plugin/rdpgfx/ffmpeg`) and the Darwin AAC decoder (`plugin/rdpsnd/aac`)
   are cgo. SolidPing ships a single static binary, so both are DELETED from
   this tree rather than left behind build tags. The bitmap codecs that remain
   are pure Go (RLE / planar / NSCodec / RemoteFX), which is exactly what the
   check needs: the connection sequence advertises bitmap capabilities only,
   and Windows falls back to plain bitmap updates when no RDPGFX/H.264
   capability is offered.

2. **Tunnel dialing.** `grdp.NewRdpClient` already accepts a
   `dialer func(string) (net.Conn, error)` instead of dialing itself — no
   patch needed. SolidPing's session hands it a one-shot dialer returning the
   caller's pre-dialed `net.Conn` (an SSH tunnel), which is what makes
   `rdp.connect` in JS scripts work through the tunnel (spec 2026-09-23-04).

3. **Session-end and input verbs SolidPing needs.** `grdp.RdpClient` did not
   expose Unicode typing or a log-off PDU. The patches live in
   `patch_solidping.go` (this fork's own file, clearly separated from
   upstream code):
   - `SendUnicodeKey(rune)` — TS_UNICODE_KEYBOARD_EVENT press+release, so
     `type()` works regardless of the target's keyboard layout;
   - `SendLogoff()` — the TS_SHUTDOWN_REQUEST data PDU, the protocol's
     "log me off" verb, which is what `end_session: logoff` sends;
   - `eventReady`-gated helpers for the check's stability wait.

4. **A target that is not trusted.** The server a check talks to may be
   hostile, and upstream parses what it sends in its own goroutines: an empty
   packet was a panic, so the end of the whole process.
   - `core/guard_solidping.go`: `core.Recover` / `core.Go` / `core.AfterFunc`.
     Every goroutine the library starts, timer callbacks included, runs under
     one of them (`plugin/rdpgfx` has its `workGroup`, which hands a worker's
     panic to the decode loop, in `guard_solidping.go`). The read loop
     (`protocol/tpkt`) turns a panic into the `error` event; the other
     goroutines call `TPKT.Fail`, which closes the connection and makes the read
     loop emit it. No loop starts again after a panic, and nothing on the way
     only logs it: upstream's recovers in `drdynvc`, `rdpsnd` and `rdpgfx` are
     gone. So is `cliprdr.ClipWatcher`, a goroutine that did nothing.
     `core.StartReadBytes`, which the library no longer calls, gives a panic to
     its callback.
   - Length checks, and errors no longer ignored, in the parsers the read loop
     feeds: `core/io.go` (`ReadBytes` refuses a negative length and never
     reserves more than what arrives), `core/socket.go`, `protocol/{tpkt,x224,
     t125,t125/gcc,t125/per,t125/ber,sec,lic,nla,pdu}`.
   - Sizes the server announces are bounded: bitmaps (`pdu.MaxBitmapPixels`),
     certificate chains, clipboard packets (by what was received), and in RDPGFX
     every area a packet names, what a payload decompresses to, and the updates
     queued for one packet (`plugin/rdpgfx/guard_solidping.go`). What a server
     makes the client keep over many packets (surfaces, bitmap cache) is only
     bounded by the memory limit of the check process.
   - The read loop starts with the first packet written, once every listener is
     registered: a server that answered fast could have its packet dropped, and
     the login then waited 30 s.

   The tests are `library_test.go` and `library_plugins_test.go` in
   `server/internal/checkers/checkrdp`, in the main module, so that `make test`
   runs them.

Patches 1 to 3 are confined to files this fork adds (`patch_solidping.go`) or
are one-line import-path rewrites. Patch 4 edits upstream functions: if you
upgrade the fork, re-apply it by hand and run those tests.
