// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"encoding/base64"
	"errors"
	"strings"
	"unicode"

	"golang.org/x/crypto/ssh"
)

// maxDeployKeyBytes caps the accepted key text. Real public keys are well
// under 1 KiB (a 16384-bit RSA key is about 3 KiB); anything larger is not a
// single public key.
const maxDeployKeyBytes = 16 * 1024

// deployKeyTypes are the public key algorithms accepted for deploy keys.
// Certificates, DSA and authorized_keys option prefixes are deliberately
// not on the list.
var deployKeyTypes = []string{
	"ssh-ed25519",
	"ecdsa-sha2-nistp256",
	"ecdsa-sha2-nistp384",
	"ecdsa-sha2-nistp521",
	"ssh-rsa",
	"sk-ssh-ed25519@openssh.com",
	"sk-ecdsa-sha2-nistp256@openssh.com",
}

// Errors returned by normalizeDeployPublicKey. Every message is fixed text:
// none of them may contain any part of the submitted input, because a
// rejected value is often a private key the caller pasted by mistake.
var (
	errDeployKeyEmpty      = errors.New("key is empty; pass the PUBLIC key text (the contents of the .pub file)")
	errDeployKeyPrivate    = errors.New("key looks like a PRIVATE key; pass the public half (the .pub file). Treat the private key as exposed and generate a new pair")
	errDeployKeyMultiLine  = errors.New("key must be a single line: the contents of one .pub file")
	errDeployKeyTooLarge   = errors.New("key is too large to be a single public key")
	errDeployKeyUnsupLine  = errors.New("key must have the form '<type> <base64> [comment]' with one of the accepted types: " + strings.Join(deployKeyTypes, ", "))
	errDeployKeyMalformed  = errors.New("key is not a valid SSH public key (the base64 data does not parse as a public key)")
	errDeployKeyTypeMisfit = errors.New("key type does not match the key data")
)

// normalizeDeployPublicKey validates in as one SSH public key line and returns
// the normalized line and its SHA256 fingerprint. It never includes input
// text in the returned error.
func normalizeDeployPublicKey(in string) (line, fingerprint string, err error) {
	in = strings.TrimSpace(in)
	if in == "" {
		return "", "", errDeployKeyEmpty
	}
	if looksLikePrivateKey(in) {
		return "", "", errDeployKeyPrivate
	}
	for _, r := range in {
		if unicode.IsControl(r) {
			return "", "", errDeployKeyMultiLine
		}
	}
	if len(in) > maxDeployKeyBytes {
		return "", "", errDeployKeyTooLarge
	}

	fields := strings.Fields(in)
	if len(fields) < 2 || !isDeployKeyType(fields[0]) {
		return "", "", errDeployKeyUnsupLine
	}
	blob, derr := base64.StdEncoding.DecodeString(fields[1])
	if derr != nil {
		return "", "", errDeployKeyMalformed
	}
	pk, perr := ssh.ParsePublicKey(blob)
	if perr != nil {
		return "", "", errDeployKeyMalformed
	}
	if pk.Type() != fields[0] {
		return "", "", errDeployKeyTypeMisfit
	}

	line = fields[0] + " " + fields[1]
	if len(fields) > 2 {
		line += " " + strings.Join(fields[2:], " ")
	}
	return line, ssh.FingerprintSHA256(pk), nil
}

// looksLikePrivateKey reports whether s is, or contains, private key material:
// a PEM/OpenSSH header of any kind, or the base64 body of an OpenSSH private
// key whose header line was dropped.
func looksLikePrivateKey(s string) bool {
	if strings.Contains(strings.ToUpper(s), "PRIVATE KEY") {
		return true
	}
	return strings.HasPrefix(s, "b3BlbnNzaC1rZXktdjE")
}

func isDeployKeyType(t string) bool {
	for _, k := range deployKeyTypes {
		if k == t {
			return true
		}
	}
	return false
}

// hasControlChars reports whether s contains any control character.
func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
