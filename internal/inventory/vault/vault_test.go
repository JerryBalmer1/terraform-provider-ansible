package vault

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// testdata/*.yml and string11.txt were produced by real ansible-vault
// (ansible-core 2.21.6, see testdata/ansible-version.txt) in a throwaway
// python:3.12-slim container. The password in testdata/password.txt is a
// test-only value.
func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecryptRealAnsibleVectors(t *testing.T) {
	pw := ReadPasswordFile(readTestdata(t, "password.txt"))
	want := readTestdata(t, "plain.yml")
	for _, name := range []string{"vault11.yml", "vault12.yml"} {
		t.Run(name, func(t *testing.T) {
			got, err := Decrypt(readTestdata(t, name), pw)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("plaintext mismatch:\n%q\nwant\n%q", got, want)
			}
		})
	}
	env, err := Parse(readTestdata(t, "vault12.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if env.Version != "1.2" || env.VaultID != "prod" {
		t.Fatalf("header = %+v", env)
	}
}

func TestDecryptRealEncryptString(t *testing.T) {
	// Strip the "my_secret: " key; the rest is the `!vault |` block.
	raw := string(readTestdata(t, "string11.txt"))
	_, block, ok := strings.Cut(raw, ":")
	if !ok {
		t.Fatal("unexpected testdata")
	}
	got, err := Decrypt([]byte(block), ReadPasswordFile(readTestdata(t, "password.txt")))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hunter2" {
		t.Fatalf("got %q", got)
	}
}

func TestWrongPassword(t *testing.T) {
	_, err := Decrypt(readTestdata(t, "vault11.yml"), []byte("nope"))
	if !errors.Is(err, ErrHMAC) {
		t.Fatalf("err = %v, want ErrHMAC", err)
	}
}

func TestRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		pt       string
	}{
		{"empty", "", ""},
		{"block-aligned", "", "0123456789abcdef"},
		{"yaml", "", "a: 1\nb: [x, y]\n"},
		{"vault-id", "dev", "secret"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ct, err := Encrypt([]byte(tc.pt), []byte("pw"), EncryptOptions{VaultID: tc.id})
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.HasSuffix(ct, []byte("\n")) {
				t.Fatal("missing trailing newline")
			}
			for _, line := range strings.Split(strings.TrimSpace(string(ct)), "\n")[1:] {
				if len(line) > lineWidth {
					t.Fatalf("line longer than %d: %d", lineWidth, len(line))
				}
			}
			pt, err := Decrypt(ct, []byte("pw"))
			if err != nil {
				t.Fatal(err)
			}
			if string(pt) != tc.pt {
				t.Fatalf("got %q want %q", pt, tc.pt)
			}
			env, _ := Parse(ct)
			if env.VaultID != tc.id {
				t.Fatalf("vault id %q want %q", env.VaultID, tc.id)
			}
		})
	}
}

func TestDeterministicWithSalt(t *testing.T) {
	salt := bytes.Repeat([]byte{7}, 32)
	a, _ := Encrypt([]byte("x"), []byte("pw"), EncryptOptions{Salt: salt})
	b, _ := Encrypt([]byte("x"), []byte("pw"), EncryptOptions{Salt: salt})
	if !bytes.Equal(a, b) {
		t.Fatal("same salt should give same envelope")
	}
}

func TestTamperDetected(t *testing.T) {
	ct, _ := Encrypt([]byte("hello world"), []byte("pw"), EncryptOptions{})
	lines := strings.Split(string(ct), "\n")
	// Flip one hex digit in the last payload line (ciphertext region).
	last := []byte(lines[len(lines)-2])
	if last[0] == '3' {
		last[0] = '4'
	} else {
		last[0] = '3'
	}
	lines[len(lines)-2] = string(last)
	if _, err := Decrypt([]byte(strings.Join(lines, "\n")), []byte("pw")); err == nil {
		t.Fatal("expected tamper error")
	}
}

func TestParseErrors(t *testing.T) {
	for name, in := range map[string]string{
		"not vault":   "hello",
		"bad cipher":  "$ANSIBLE_VAULT;1.1;DES\n3030\n",
		"bad version": "$ANSIBLE_VAULT;9.9;AES256\n3030\n",
		"no id 1.2":   "$ANSIBLE_VAULT;1.2;AES256\n3030\n",
		"no payload":  "$ANSIBLE_VAULT;1.1;AES256\n",
	} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if _, err := Decrypt([]byte("$ANSIBLE_VAULT;1.1;AES256\nzz\n"), []byte("pw")); !errors.Is(err, ErrMalformedVault) {
		t.Errorf("bad hex: %v", err)
	}
	if _, err := Encrypt([]byte("x"), nil, EncryptOptions{}); !errors.Is(err, ErrEmptyPassword) {
		t.Errorf("empty password: %v", err)
	}
}
