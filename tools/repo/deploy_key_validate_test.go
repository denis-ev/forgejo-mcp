// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package repo

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// marker is placed inside every rejected input; it must never come back.
const marker = "LEAKMARKER0123456789"

func pubLine(t *testing.T, pub any, comment string) string {
	t.Helper()
	pk, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	l := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	if comment != "" {
		l += " " + comment
	}
	return l
}

// skLine builds an sk-* public key by hand: the blob layout is
// string type, string curve (ecdsa only), string point/key, string application.
func skLine(t *testing.T, typ string) string {
	t.Helper()
	var blob []byte
	switch typ {
	case "sk-ssh-ed25519@openssh.com":
		pub, _, _ := ed25519.GenerateKey(rand.Reader)
		blob = ssh.Marshal(struct {
			Type, Key, App string
		}{typ, string(pub), "ssh:"})
	case "sk-ecdsa-sha2-nistp256@openssh.com":
		k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		pt := elliptic.Marshal(elliptic.P256(), k.X, k.Y)
		blob = ssh.Marshal(struct {
			Type, Curve, Key, App string
		}{typ, "nistp256", string(pt), "ssh:"})
	}
	return typ + " " + base64.StdEncoding.EncodeToString(blob)
}

func goodKeys(t *testing.T) map[string]string {
	t.Helper()
	edPub, _, _ := ed25519.GenerateKey(rand.Reader)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	out := map[string]string{
		"ssh-ed25519": pubLine(t, edPub, ""),
		"ssh-rsa":     pubLine(t, &rsaKey.PublicKey, ""),
	}
	for name, c := range map[string]elliptic.Curve{
		"ecdsa-sha2-nistp256": elliptic.P256(),
		"ecdsa-sha2-nistp384": elliptic.P384(),
		"ecdsa-sha2-nistp521": elliptic.P521(),
	} {
		k, _ := ecdsa.GenerateKey(c, rand.Reader)
		out[name] = pubLine(t, &k.PublicKey, "")
	}
	out["sk-ssh-ed25519@openssh.com"] = skLine(t, "sk-ssh-ed25519@openssh.com")
	out["sk-ecdsa-sha2-nistp256@openssh.com"] = skLine(t, "sk-ecdsa-sha2-nistp256@openssh.com")
	return out
}

func TestNormalizeDeployPublicKeyAcceptsAllTypes(t *testing.T) {
	keys := goodKeys(t)
	if len(keys) != len(deployKeyTypes) {
		t.Fatalf("test covers %d types, validator accepts %d", len(keys), len(deployKeyTypes))
	}
	for typ, line := range keys {
		for name, in := range map[string]string{
			"plain":    line,
			"newline":  line + "\n",
			"comment":  line + " host one@example",
			"trailing": "  " + line + " c\r\n",
		} {
			t.Run(typ+"/"+name, func(t *testing.T) {
				got, fp, err := normalizeDeployPublicKey(in)
				if err != nil {
					t.Fatalf("rejected: %v", err)
				}
				if !strings.HasPrefix(got, typ+" ") || strings.ContainsAny(got, "\r\n") {
					t.Errorf("bad normalized line %q", got)
				}
				if !strings.HasPrefix(fp, "SHA256:") {
					t.Errorf("fingerprint %q", fp)
				}
			})
		}
	}
}

func privateKeyFixtures(t *testing.T) map[string]string {
	t.Helper()
	_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)

	pkcs8, _ := x509.MarshalPKCS8PrivateKey(edPriv)
	ecDER, _ := x509.MarshalECPrivateKey(ecKey)
	blk, err := ssh.MarshalPrivateKey(edPriv, "")
	if err != nil {
		t.Fatal(err)
	}
	openssh := string(pem.EncodeToMemory(blk))
	return map[string]string{
		"openssh": openssh,
		"rsa":     string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)})),
		"ec":      string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: ecDER})),
		"pkcs8":   string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})),
		// the base64 body of an OpenSSH key with its header lines dropped
		"headerless": strings.ReplaceAll(strings.TrimSpace(strings.SplitN(strings.SplitN(openssh, "\n", 2)[1], "-----END", 2)[0]), "\n", ""),
		"lowercase":  "-----begin private key-----",
	}
}

func TestNormalizeDeployPublicKeyRejects(t *testing.T) {
	good := goodKeys(t)["ssh-ed25519"]
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	parts := strings.Fields(good)

	cases := map[string]string{}
	for k, v := range privateKeyFixtures(t) {
		cases["private-"+k] = v
	}
	cases["two-lines"] = good + "\n" + good
	cases["crlf-inside"] = parts[0] + " " + parts[1] + "\r\n" + marker
	cases["options-prefix"] = `command="` + marker + `" ` + good
	cases["certificate"] = "ssh-ed25519-cert-v01@openssh.com " + parts[1] + " " + marker
	cases["dsa"] = "ssh-dss " + parts[1] + " " + marker
	cases["bad-base64"] = "ssh-ed25519 !!!" + marker + "!!!"
	cases["wrong-blob"] = "ssh-ed25519 " + base64.StdEncoding.EncodeToString([]byte(marker))
	cases["type-mismatch"] = "ssh-rsa " + parts[1] + " " + marker
	cases["type-only"] = "ssh-ed25519"
	cases["empty"] = "  \n "
	cases["oversized"] = parts[0] + " " + strings.Repeat("A", maxDeployKeyBytes)
	cases["control-char"] = good + " c\x00" + marker
	cases["rsa-private-body"] = "ssh-rsa " + base64.StdEncoding.EncodeToString(x509.MarshalPKCS1PrivateKey(rsaKey))
	_ = rsaKey

	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(in, marker) && len(in) < 2000 {
				// fixtures without the marker: embed it in a comment-free way
				in += "\n" + marker
			}
			_, _, err := normalizeDeployPublicKey(in)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), marker) {
				t.Errorf("error echoes input: %v", err)
			}
			for _, f := range strings.Fields(in) {
				if len(f) > 20 && strings.Contains(err.Error(), f) {
					t.Errorf("error echoes a key part: %v", err)
				}
			}
		})
	}
}

func TestNormalizeDeployPublicKeyPrivateAdvice(t *testing.T) {
	for name, in := range privateKeyFixtures(t) {
		_, _, err := normalizeDeployPublicKey(in)
		if err == nil || !strings.Contains(err.Error(), "PRIVATE") || !strings.Contains(err.Error(), "new pair") {
			t.Errorf("%s: want private-key advice, got %v", name, err)
		}
	}
}
