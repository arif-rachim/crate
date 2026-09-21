package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/crypto/scrypt"
	"golang.org/x/term"
)

// Archives are optionally encrypted because they carry the working tree as it
// is, .env files included. zstd has no encryption of its own, so we wrap the
// compressed stream in chunked AES-256-GCM.
//
// Layout: magic | version | N | r | p | salt | chunk*
// Each chunk is a 4-byte big-endian ciphertext length followed by the sealed
// bytes; a zero length terminates the stream, which is what lets a truncated
// archive be detected instead of silently decoding short.

const encMagic = "CRATE1"

const (
	encVersion  = 1
	saltLen     = 16
	chunkSize   = 1 << 20
	scryptN     = 1 << 16
	scryptR     = 8
	scryptP     = 1
	encHeaderSz = len(encMagic) + 1 + 4*3 + saltLen
)

func deriveKey(password, salt []byte, n, r, p int) ([]byte, error) {
	return scrypt.Key(password, salt, n, r, p, 32)
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func nonceFor(ctr uint64) []byte {
	var n [12]byte
	binary.BigEndian.PutUint64(n[4:], ctr)
	return n[:]
}

type encWriter struct {
	w    io.Writer
	aead cipher.AEAD
	buf  []byte
	ctr  uint64
}

// newEncWriter writes the header and returns a writer that seals everything
// written through it.
func newEncWriter(w io.Writer, password []byte) (*encWriter, error) {
	salt := make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	hdr := make([]byte, 0, encHeaderSz)
	hdr = append(hdr, encMagic...)
	hdr = append(hdr, encVersion)
	hdr = binary.BigEndian.AppendUint32(hdr, scryptN)
	hdr = binary.BigEndian.AppendUint32(hdr, scryptR)
	hdr = binary.BigEndian.AppendUint32(hdr, scryptP)
	hdr = append(hdr, salt...)
	if _, err := w.Write(hdr); err != nil {
		return nil, err
	}
	key, err := deriveKey(password, salt, scryptN, scryptR, scryptP)
	if err != nil {
		return nil, err
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return &encWriter{w: w, aead: aead, buf: make([]byte, 0, chunkSize)}, nil
}

func (e *encWriter) Write(p []byte) (int, error) {
	total := len(p)
	for len(p) > 0 {
		space := chunkSize - len(e.buf)
		if space > len(p) {
			space = len(p)
		}
		e.buf = append(e.buf, p[:space]...)
		p = p[space:]
		if len(e.buf) == chunkSize {
			if err := e.flush(); err != nil {
				return 0, err
			}
		}
	}
	return total, nil
}

func (e *encWriter) flush() error {
	if len(e.buf) == 0 {
		return nil
	}
	sealed := e.aead.Seal(nil, nonceFor(e.ctr), e.buf, nil)
	e.ctr++
	e.buf = e.buf[:0]
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(sealed)))
	if _, err := e.w.Write(l[:]); err != nil {
		return err
	}
	_, err := e.w.Write(sealed)
	return err
}

// Close flushes the last chunk and writes the zero-length terminator.
func (e *encWriter) Close() error {
	if err := e.flush(); err != nil {
		return err
	}
	var zero [4]byte
	_, err := e.w.Write(zero[:])
	return err
}

type encReader struct {
	r    io.Reader
	aead cipher.AEAD
	buf  []byte
	ctr  uint64
	done bool
}

func newEncReader(r io.Reader, password []byte) (*encReader, error) {
	hdr := make([]byte, encHeaderSz)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return nil, errors.New("arsip terenkripsi tidak lengkap")
	}
	off := len(encMagic)
	if hdr[off] != encVersion {
		return nil, fmt.Errorf("versi enkripsi %d tidak dikenal", hdr[off])
	}
	off++
	n := int(binary.BigEndian.Uint32(hdr[off:]))
	r8 := int(binary.BigEndian.Uint32(hdr[off+4:]))
	p := int(binary.BigEndian.Uint32(hdr[off+8:]))
	salt := hdr[off+12:]
	key, err := deriveKey(password, salt, n, r8, p)
	if err != nil {
		return nil, err
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return &encReader{r: r, aead: aead}, nil
}

func (e *encReader) Read(p []byte) (int, error) {
	for len(e.buf) == 0 {
		if e.done {
			return 0, io.EOF
		}
		if err := e.next(); err != nil {
			return 0, err
		}
	}
	n := copy(p, e.buf)
	e.buf = e.buf[n:]
	return n, nil
}

func (e *encReader) next() error {
	var l [4]byte
	if _, err := io.ReadFull(e.r, l[:]); err != nil {
		return errors.New("arsip terpotong sebelum penanda akhir")
	}
	size := binary.BigEndian.Uint32(l[:])
	if size == 0 {
		e.done = true
		return nil
	}
	sealed := make([]byte, size)
	if _, err := io.ReadFull(e.r, sealed); err != nil {
		return errors.New("arsip terpotong di tengah blok")
	}
	plain, err := e.aead.Open(nil, nonceFor(e.ctr), sealed, nil)
	if err != nil {
		return errors.New("password salah atau arsip rusak")
	}
	e.ctr++
	e.buf = plain
	return nil
}

// readPassword takes the password from CRATE_PASSWORD when set, otherwise
// prompts. It is never accepted as a command-line argument, which would leave
// it visible in the process list and the shell history.
func readPassword(confirm bool) ([]byte, error) {
	if env := os.Getenv("CRATE_PASSWORD"); env != "" {
		return []byte(env), nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil, errors.New("tidak ada terminal untuk meminta password; set CRATE_PASSWORD")
	}
	fmt.Fprint(os.Stderr, "Password: ")
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return nil, err
	}
	if len(pw) == 0 {
		return nil, errors.New("password kosong")
	}
	if confirm {
		fmt.Fprint(os.Stderr, "Ulangi password: ")
		again, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return nil, err
		}
		if string(pw) != string(again) {
			return nil, errors.New("password tidak sama")
		}
	}
	return pw, nil
}

// looksEncrypted peeks at the first bytes of a file.
func looksEncrypted(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(encMagic))
	if _, err := io.ReadFull(f, buf); err != nil {
		return false
	}
	return string(buf) == encMagic
}
