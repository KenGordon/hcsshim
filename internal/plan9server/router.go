// Package plan9server serves Plan9 (9P2000.L) shares to a utility VM from a
// Linux host, where HCS's Plan9 server is not available.
//
// The guest mounts every share over its own connection to one vsock port,
// naming the share in the attach request (aname), exactly as with HCS. The
// router in this file accepts those connections, answers the version
// handshake, and hands each connection to the helper process that serves the
// named share (see helper_linux.go), which serves only that share.
package plan9server

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

const (
	msgRlerror  = 7
	msgTversion = 100
	msgRversion = 101
	msgTauth    = 102
	msgTattach  = 104

	noTag = 0xffff

	// version is the only protocol the helpers speak.
	version = "9P2000.L"
	// maxMessageSize matches the helpers' (github.com/hugelgupf/p9) limit.
	maxMessageSize = 4 << 20

	headerSize = 7 // size[4] type[1] tag[2]

	errnoENOENT = 2
	errnoEINVAL = 22
	errnoENOSYS = 38
)

func readFrame(r io.Reader, limit uint32) ([]byte, error) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return nil, err
	}
	n := binary.LittleEndian.Uint32(size[:])
	if n < headerSize || n > limit {
		return nil, fmt.Errorf("9P message size %d out of range", n)
	}
	f := make([]byte, n)
	copy(f, size[:])
	if _, err := io.ReadFull(r, f[4:]); err != nil {
		return nil, err
	}
	return f, nil
}

func frameType(f []byte) uint8 { return f[4] }
func frameTag(f []byte) uint16 { return binary.LittleEndian.Uint16(f[5:7]) }

type encoder struct{ b []byte }

func newFrame(typ uint8, tag uint16) *encoder {
	e := &encoder{b: make([]byte, headerSize, 64)}
	e.b[4] = typ
	binary.LittleEndian.PutUint16(e.b[5:], tag)
	return e
}

func (e *encoder) u32(v uint32) *encoder { e.b = binary.LittleEndian.AppendUint32(e.b, v); return e }
func (e *encoder) str(s string) *encoder {
	e.b = binary.LittleEndian.AppendUint16(e.b, uint16(len(s)))
	e.b = append(e.b, s...)
	return e
}
func (e *encoder) bytes() []byte {
	binary.LittleEndian.PutUint32(e.b, uint32(len(e.b)))
	return e.b
}

type decoder struct {
	b   []byte
	err error
}

func (d *decoder) u32() uint32 {
	if d.err != nil || len(d.b) < 4 {
		d.err = errors.New("short 9P message")
		return 0
	}
	v := binary.LittleEndian.Uint32(d.b)
	d.b = d.b[4:]
	return v
}

func (d *decoder) str() string {
	if d.err != nil || len(d.b) < 2 {
		d.err = errors.New("short 9P message")
		return ""
	}
	n := int(binary.LittleEndian.Uint16(d.b))
	if len(d.b) < 2+n {
		d.err = errors.New("short 9P message")
		return ""
	}
	s := string(d.b[2 : 2+n])
	d.b = d.b[2+n:]
	return s
}

func parseVersion(f []byte) (msize uint32, ver string, err error) {
	d := &decoder{b: f[headerSize:]}
	msize = d.u32()
	ver = d.str()
	return msize, ver, d.err
}

func encodeVersion(typ uint8, tag uint16, msize uint32, ver string) []byte {
	return newFrame(typ, tag).u32(msize).str(ver).bytes()
}

// parseAttach returns the share named by a Tattach.
func parseAttach(f []byte) (string, error) {
	d := &decoder{b: f[headerSize:]}
	d.u32() // fid
	d.u32() // afid
	d.str() // uname
	aname := d.str()
	if d.err != nil {
		return "", d.err
	}
	return strings.TrimPrefix(aname, "/"), nil
}

func encodeLerror(tag uint16, errno uint32) []byte {
	return newFrame(msgRlerror, tag).u32(errno).bytes()
}

// dialer connects to the helper serving a share.
type dialer func() (net.Conn, error)

// route runs the start of a guest connection: it negotiates the version,
// waits for an attach naming a share that lookup knows, then joins the
// connection to that share's helper. It closes c.
func route(c net.Conn, lookup func(name string) dialer) error {
	defer c.Close()
	var msize uint32
	for {
		limit := uint32(maxMessageSize)
		if msize != 0 {
			limit = msize
		}
		f, err := readFrame(c, limit)
		if err != nil {
			return err
		}
		switch frameType(f) {
		case msgTversion:
			m, ver, err := parseVersion(f)
			if err != nil {
				return err
			}
			// Answer extended versions (9P2000.L.Google.N) with the base
			// version, which every 9P2000.L client accepts.
			if !strings.HasPrefix(ver, version) || m < headerSize+64 {
				msize = 0
				if _, err := c.Write(encodeVersion(msgRversion, frameTag(f), 0, "unknown")); err != nil {
					return err
				}
				continue
			}
			msize = min(m, maxMessageSize)
			if _, err := c.Write(encodeVersion(msgRversion, frameTag(f), msize, version)); err != nil {
				return err
			}
		case msgTattach:
			if msize == 0 {
				return errors.New("9P attach before version")
			}
			name, err := parseAttach(f)
			if err != nil {
				return err
			}
			dial := lookup(name)
			if dial == nil {
				if _, err := c.Write(encodeLerror(frameTag(f), errnoENOENT)); err != nil {
					return err
				}
				continue
			}
			h, err := dial()
			if err != nil {
				return fmt.Errorf("connect to the server for share %q: %w", name, err)
			}
			return join(c, h, msize, f)
		case msgTauth:
			if _, err := c.Write(encodeLerror(frameTag(f), errnoENOSYS)); err != nil {
				return err
			}
		default:
			if _, err := c.Write(encodeLerror(frameTag(f), errnoEINVAL)); err != nil {
				return err
			}
		}
	}
}

// join repeats the version handshake with the helper, forwards the attach,
// and then copies messages both ways until either side closes. The guest
// attaches again on the same connection for each user that accesses the
// mount, with the same attach name; the helper serves the share under its
// name, so those need no routing.
func join(c, h net.Conn, msize uint32, attach []byte) error {
	defer h.Close()
	if _, err := h.Write(encodeVersion(msgTversion, noTag, msize, version)); err != nil {
		return err
	}
	f, err := readFrame(h, maxMessageSize)
	if err != nil {
		return err
	}
	m, ver, err := parseVersion(f)
	if err != nil || frameType(f) != msgRversion || m != msize || ver != version {
		return fmt.Errorf("share server negotiated %q msize %d, want %q msize %d", ver, m, version, msize)
	}
	if _, err := h.Write(attach); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(c, h)
		_ = c.Close()
		close(done)
	}()
	_, _ = io.Copy(h, c)
	_ = h.Close()
	<-done
	return nil
}
