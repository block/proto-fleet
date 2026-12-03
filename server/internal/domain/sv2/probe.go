package sv2

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/btcsuite/btcd/btcec/v2/schnorr"

	"github.com/block/proto-fleet/server/internal/domain/fleeterror"
)

// Default cap for the dial portion of HandshakeProbe; the Noise
// handshake itself has its own deadline.
const DefaultTCPDialTimeout = 10 * time.Second

// X25519 public-key length used by the SRI v1.x Noise NX handshake.
const noisePoolKeyLen = 32

// SRI publishes authority pubkeys in a 38-byte base58check frame:
// 2-byte little-endian version (1) || 32 X-coordinate bytes || 4-byte SHA256d checksum.
// We strip the framing without verifying the checksum — Noise itself
// authenticates the key over the wire.
const sriFramedPoolKeyLen = 2 + noisePoolKeyLen + 4

var ErrMissingNoiseKey = errors.New("stratum2+ URL is missing the /<authority_pubkey> path component")

// PoolNoiseKeyFromURL extracts the authority pubkey from a Braiins-style
// SV2 URL (stratum2+tcp://HOST:PORT/<pubkey>). Accepts base58 raw or
// SRI-framed forms, plus hex. The decoded 32 bytes must parse as a
// BIP340 X-only secp256k1 public key — same constraint the handshake
// imposes, applied here so a mistyped key is rejected upfront.
func PoolNoiseKeyFromURL(stratumURL string) ([]byte, error) {
	u, err := url.Parse(stratumURL)
	if err != nil {
		return nil, fmt.Errorf("parse stratum URL: %w", err)
	}
	encoded := strings.TrimPrefix(u.Path, "/")
	if encoded == "" {
		return nil, ErrMissingNoiseKey
	}
	key, ok := decodeAuthorityKey(encoded)
	if !ok {
		return nil, fmt.Errorf("authority pubkey %q must decode to %d bytes (raw) or %d bytes (SRI framed) via base58, or %d bytes via hex",
			encoded, noisePoolKeyLen, sriFramedPoolKeyLen, noisePoolKeyLen)
	}
	if _, err := schnorr.ParsePubKey(key); err != nil {
		return nil, fmt.Errorf("authority pubkey %q is not a valid secp256k1 X-only public key: %w", encoded, err)
	}
	return key, nil
}

// CanonicalAuthorityPublicKeyFromURL normalizes any accepted SV2 URL authority key
// (raw base58, SRI-framed base58check, or hex) into SRI's 38-byte Base58Check
// Secp256k1PublicKey format required by translator_sv2 TOML configuration.
func CanonicalAuthorityPublicKeyFromURL(stratumURL string) (string, error) {
	key, err := PoolNoiseKeyFromURL(stratumURL)
	if err != nil {
		return "", err
	}
	framed := make([]byte, 0, sriFramedPoolKeyLen)
	framed = append(framed, 1, 0)
	framed = append(framed, key...)
	first := sha256.Sum256(framed)
	second := sha256.Sum256(first[:])
	framed = append(framed, second[:4]...)
	return encodeBase58(framed), nil
}

func decodeAuthorityKey(encoded string) ([]byte, bool) {
	if decoded, err := decodeBase58(encoded); err == nil {
		switch len(decoded) {
		case noisePoolKeyLen:
			return decoded, true
		case sriFramedPoolKeyLen:
			return decoded[2 : 2+noisePoolKeyLen], true
		}
	}
	if key, err := decodeHex(encoded); err == nil && len(key) == noisePoolKeyLen {
		return key, true
	}
	return nil, false
}

func addressFromStratumURL(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("stratum URL is empty")
	}
	if !isSupportedScheme(raw) {
		return "", fmt.Errorf("unsupported stratum URL scheme: %q", raw)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parsing stratum URL %q: %w", raw, err)
	}
	host := u.Hostname()
	port := u.Port()
	if host == "" {
		return "", fmt.Errorf("stratum URL %q has no host", raw)
	}
	if port == "" {
		return "", fmt.Errorf("stratum URL %q requires an explicit port", raw)
	}
	return net.JoinHostPort(host, port), nil
}

// IsSV2URL reports whether the URL is a Stratum V2 scheme. Case-insensitive.
func IsSV2URL(raw string) bool {
	return strings.HasPrefix(strings.ToLower(raw), "stratum2+tcp://")
}

// ValidatePoolURL is the semantic check for SV2 pool URLs; non-SV2
// URLs pass through. Run at every pool URL entry point.
func ValidatePoolURL(rawURL string) error {
	if !IsSV2URL(rawURL) {
		return nil
	}
	if _, err := PoolNoiseKeyFromURL(rawURL); err != nil {
		return fleeterror.NewInvalidArgumentErrorf("invalid Stratum V2 pool URL: %v", err)
	}
	return nil
}

func isSupportedScheme(raw string) bool {
	return IsSV2URL(raw)
}

// Bitcoin alphabet — used by Braiins V2 to encode the authority pubkey.
const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// SRI's longest legitimate authority key is 38 bytes (1 version + 1 prefix +
// 32 X-coord + 4 checksum), which encodes to ~52 base58 chars. Reject
// anything materially longer rather than spending CPU on attacker input.
const maxBase58Len = 80

func decodeBase58(s string) ([]byte, error) {
	if s == "" {
		return nil, fmt.Errorf("empty input")
	}
	if len(s) > maxBase58Len {
		return nil, fmt.Errorf("base58 input too long: %d > %d", len(s), maxBase58Len)
	}
	leadingZeros := 0
	for _, c := range s {
		if c != '1' {
			break
		}
		leadingZeros++
	}
	// Pre-size the working buffer once. log2(58)/8 ≈ 0.7325, +1 for rounding.
	// Multiply right-to-left into the fixed buffer; no per-char reallocations.
	capacity := len(s)*733/1000 + 1
	buf := make([]byte, capacity)
	written := 0
	for _, c := range s {
		idx := strings.IndexRune(base58Alphabet, c)
		if idx < 0 {
			return nil, fmt.Errorf("invalid base58 character %q", c)
		}
		carry := idx
		for i := capacity - 1; i >= capacity-written; i-- {
			carry += int(buf[i]) * 58
			buf[i] = byte(carry & 0xff)
			carry >>= 8
		}
		for carry > 0 {
			written++
			buf[capacity-written] = byte(carry & 0xff)
			carry >>= 8
		}
	}
	num := buf[capacity-written:]
	out := make([]byte, leadingZeros+len(num))
	copy(out[leadingZeros:], num)
	return out, nil
}

func encodeBase58(src []byte) string {
	if len(src) == 0 {
		return ""
	}
	leadingZeros := 0
	for leadingZeros < len(src) && src[leadingZeros] == 0 {
		leadingZeros++
	}
	value := append([]byte(nil), src...)
	encoded := make([]byte, 0, len(src)*138/100+1)
	start := leadingZeros
	for start < len(value) {
		remainder := 0
		for i := start; i < len(value); i++ {
			dividend := remainder*256 + int(value[i])
			value[i] = byte(dividend / 58)
			remainder = dividend % 58
		}
		encoded = append(encoded, base58Alphabet[remainder])
		for start < len(value) && value[start] == 0 {
			start++
		}
	}
	for range leadingZeros {
		encoded = append(encoded, base58Alphabet[0])
	}
	for left, right := 0, len(encoded)-1; left < right; left, right = left+1, right-1 {
		encoded[left], encoded[right] = encoded[right], encoded[left]
	}
	return string(encoded)
}

func decodeHex(s string) ([]byte, error) {
	if len(s)%2 != 0 {
		return nil, fmt.Errorf("hex length must be even, got %d", len(s))
	}
	out := make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		hi, err := hexNibble(s[2*i])
		if err != nil {
			return nil, err
		}
		lo, err := hexNibble(s[2*i+1])
		if err != nil {
			return nil, err
		}
		out[i] = hi<<4 | lo
	}
	return out, nil
}

func hexNibble(c byte) (byte, error) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', nil
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, nil
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, nil
	}
	return 0, fmt.Errorf("invalid hex character %q", c)
}
