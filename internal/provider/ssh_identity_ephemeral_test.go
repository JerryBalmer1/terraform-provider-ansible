package provider

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
	"golang.org/x/crypto/ssh"
)

func TestLoadSSHIdentity_keyFormats(t *testing.T) {
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)
	rsaKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	ecKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	opensshEd, _ := ssh.MarshalPrivateKey(edKey, "")
	encryptedEd, _ := ssh.MarshalPrivateKeyWithPassphrase(edKey, "", []byte("hunter2"))
	pkcs8, _ := x509.MarshalPKCS8PrivateKey(ecKey)

	for name, tc := range map[string]struct {
		pem        []byte
		passphrase string
		keyType    string
		wantErr    string
	}{
		"openssh ed25519": {pem: pem.EncodeToMemory(opensshEd), keyType: "ssh-ed25519"},
		"encrypted":       {pem: pem.EncodeToMemory(encryptedEd), passphrase: "hunter2", keyType: "ssh-ed25519"},
		"no passphrase":   {pem: pem.EncodeToMemory(encryptedEd), wantErr: "set passphrase"},
		"bad passphrase":  {pem: pem.EncodeToMemory(encryptedEd), passphrase: "nope", wantErr: "decrypting"},
		"pkcs1 rsa":       {pem: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}), keyType: "ssh-rsa"},
		"pkcs8 ecdsa":     {pem: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}), keyType: "ecdsa-sha2-nistp256"},
		"garbage":         {pem: []byte("nope"), wantErr: "no key found"},
	} {
		t.Run(name, func(t *testing.T) {
			id, err := loadSSHIdentity(tc.pem, tc.passphrase, "me@test")
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if id.keyType != tc.keyType || !strings.HasPrefix(id.fingerprint, "SHA256:") || !strings.HasSuffix(id.public, " me@test") {
				t.Fatalf("got %+v", id)
			}
			// The re-encoded key must parse without a passphrase and match.
			signer, err := ssh.ParsePrivateKey([]byte(id.privateOpenSSH))
			if err != nil {
				t.Fatal(err)
			}
			if ssh.FingerprintSHA256(signer.PublicKey()) != id.fingerprint {
				t.Fatal("fingerprint mismatch after re-encoding")
			}
		})
	}
}

func TestAccSSHIdentity_echo(t *testing.T) {
	_, edKey, _ := ed25519.GenerateKey(rand.Reader)
	block, _ := ssh.MarshalPrivateKeyWithPassphrase(edKey, "", []byte("pp"))
	keyPEM := string(pem.EncodeToMemory(block))
	signer, _ := ssh.NewSignerFromKey(edKey)
	fp := ssh.FingerprintSHA256(signer.PublicKey())

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   ephemeralVersionChecks,
		ProtoV6ProviderFactories: echoFactories(),
		Steps: []resource.TestStep{{
			Config: fmt.Sprintf(`
ephemeral "ansible_ssh_identity" "k" {
  private_key = %q
  passphrase  = "pp"
}

provider "echo" {
  data = {
    type        = ephemeral.ansible_ssh_identity.k.key_type
    fingerprint = ephemeral.ansible_ssh_identity.k.fingerprint_sha256
    public      = ephemeral.ansible_ssh_identity.k.public_key
    private     = ephemeral.ansible_ssh_identity.k.private_key_openssh
  }
}

resource "echo" "test" {}
`, keyPEM),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("type"), knownvalue.StringExact("ssh-ed25519")),
				statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("fingerprint"), knownvalue.StringExact(fp)),
				statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("public"), knownvalue.StringRegexp(regexp.MustCompile(`^ssh-ed25519 AAAA`))),
				statecheck.ExpectKnownValue("echo.test", tfjsonpath.New("data").AtMapKey("private"), knownvalue.StringRegexp(regexp.MustCompile(`^-----BEGIN OPENSSH PRIVATE KEY-----`))),
			},
		}},
	})
}
