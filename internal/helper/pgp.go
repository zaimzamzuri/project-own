package helper

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// primaryFingerprint returns the v4 fingerprint of the first public key packet
// in a binary OpenPGP keyring: SHA-1 over 0x99, the two-byte body length and
// the packet body (RFC 4880, section 12.2).
func primaryFingerprint(keyring []byte) (string, error) {
	b := keyring
	for len(b) > 0 {
		tag, body, rest, err := nextPacket(b)
		if err != nil {
			return "", err
		}
		if tag == 6 { // public key
			if len(body) == 0 || body[0] != 4 {
				return "", errors.New("only version 4 keys are supported")
			}
			h := sha1.New()
			h.Write([]byte{0x99, byte(len(body) >> 8), byte(len(body))})
			h.Write(body)
			return strings.ToUpper(hex.EncodeToString(h.Sum(nil))), nil
		}
		b = rest
	}
	return "", errors.New("no public key in keyring")
}

func nextPacket(b []byte) (tag int, body, rest []byte, err error) {
	if len(b) < 2 || b[0]&0x80 == 0 {
		return 0, nil, nil, errors.New("not an OpenPGP packet")
	}
	var n, hdr int
	if b[0]&0x40 != 0 { // new format
		tag = int(b[0] & 0x3f)
		switch l := int(b[1]); {
		case l < 192:
			n, hdr = l, 2
		case l < 224:
			if len(b) < 3 {
				return 0, nil, nil, errors.New("short packet")
			}
			n, hdr = (l-192)<<8+int(b[2])+192, 3
		case l == 255:
			if len(b) < 6 {
				return 0, nil, nil, errors.New("short packet")
			}
			n, hdr = int(b[2])<<24|int(b[3])<<16|int(b[4])<<8|int(b[5]), 6
		default:
			return 0, nil, nil, errors.New("partial packet lengths are not supported")
		}
	} else { // old format
		tag = int(b[0]&0x3c) >> 2
		switch b[0] & 3 {
		case 0:
			n, hdr = int(b[1]), 2
		case 1:
			if len(b) < 3 {
				return 0, nil, nil, errors.New("short packet")
			}
			n, hdr = int(b[1])<<8|int(b[2]), 3
		case 2:
			if len(b) < 5 {
				return 0, nil, nil, errors.New("short packet")
			}
			n, hdr = int(b[1])<<24|int(b[2])<<16|int(b[3])<<8|int(b[4]), 5
		default:
			return 0, nil, nil, errors.New("indeterminate packet length")
		}
	}
	if n < 0 || hdr+n > len(b) {
		return 0, nil, nil, errors.New("packet runs past the end")
	}
	return tag, b[hdr : hdr+n], b[hdr+n:], nil
}

// dearmor turns an ASCII-armored key ("-----BEGIN PGP PUBLIC KEY BLOCK-----")
// into the binary form apt reads; binary input comes back unchanged.
func dearmor(b []byte) ([]byte, error) {
	text := strings.TrimSpace(string(b))
	if !strings.HasPrefix(text, "-----BEGIN PGP PUBLIC KEY BLOCK-----") {
		return b, nil
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var body strings.Builder
	inBody := false
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "-----END"):
			out, err := base64.StdEncoding.DecodeString(body.String())
			if err != nil {
				return nil, fmt.Errorf("bad armored key: %w", err)
			}
			return out, nil
		case !inBody:
			if line == "" { // headers end at the first blank line
				inBody = true
			}
		case strings.HasPrefix(line, "="): // the checksum line
		default:
			body.WriteString(line)
		}
	}
	return nil, errors.New("armored key has no end line")
}
