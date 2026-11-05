package provider

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"golang.org/x/crypto/ssh"
)

var _ ephemeral.EphemeralResource = (*sshIdentityEphemeral)(nil)

// NewSSHIdentityEphemeral returns the ansible_ssh_identity ephemeral resource.
func NewSSHIdentityEphemeral() ephemeral.EphemeralResource { return &sshIdentityEphemeral{} }

type sshIdentityEphemeral struct{}

type sshIdentityModel struct {
	PrivateKey        types.String `tfsdk:"private_key"`
	PrivateKeyFile    types.String `tfsdk:"private_key_file"`
	Passphrase        types.String `tfsdk:"passphrase"`
	Comment           types.String `tfsdk:"comment"`
	PrivateKeyOpenSSH types.String `tfsdk:"private_key_openssh"`
	PublicKey         types.String `tfsdk:"public_key"`
	FingerprintSHA256 types.String `tfsdk:"fingerprint_sha256"`
	KeyType           types.String `tfsdk:"key_type"`
}

func (e *sshIdentityEphemeral) Metadata(_ context.Context, req ephemeral.MetadataRequest, resp *ephemeral.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_ssh_identity"
}

func (e *sshIdentityEphemeral) Schema(_ context.Context, _ ephemeral.SchemaRequest, resp *ephemeral.SchemaResponse) {
	oneOf := []validator.String{stringvalidator.ExactlyOneOf(path.MatchRoot("private_key"), path.MatchRoot("private_key_file"))}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Loads an SSH private key in memory, decrypting it if needed, and returns it as an " +
			"unencrypted OpenSSH key for a run's write-only `ssh_private_key`, plus its public half. Nothing is stored in " +
			"plan or state, and the key is never written to disk by this resource. RSA, ECDSA and Ed25519 keys in OpenSSH, " +
			"PKCS#1, PKCS#8 or SEC1 PEM form are accepted.",
		Attributes: map[string]schema.Attribute{
			"private_key": schema.StringAttribute{
				Optional: true, Sensitive: true, Validators: oneOf,
				MarkdownDescription: "PEM private key content. Exactly one of `private_key` or `private_key_file`.",
			},
			"private_key_file": schema.StringAttribute{
				Optional: true, Validators: oneOf,
				MarkdownDescription: "Path to a PEM private key file.",
			},
			"passphrase": schema.StringAttribute{
				Optional: true, Sensitive: true,
				MarkdownDescription: "Passphrase for an encrypted key.",
			},
			"comment": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Comment appended to `public_key` and embedded in `private_key_openssh`.",
			},
			"private_key_openssh": schema.StringAttribute{
				Computed: true, Sensitive: true,
				MarkdownDescription: "The key re-encoded as an unencrypted OpenSSH private key (`-----BEGIN OPENSSH PRIVATE KEY-----`).",
			},
			"public_key": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "Public key in `authorized_keys` format.",
			},
			"fingerprint_sha256": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "`SHA256:` fingerprint as printed by `ssh-keygen -l`.",
			},
			"key_type": schema.StringAttribute{
				Computed:            true,
				MarkdownDescription: "SSH key type, for example `ssh-ed25519`, `ssh-rsa` or `ecdsa-sha2-nistp256`.",
			},
		},
	}
}

func (e *sshIdentityEphemeral) Open(ctx context.Context, req ephemeral.OpenRequest, resp *ephemeral.OpenResponse) {
	var m sshIdentityModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	keyPEM := []byte(m.PrivateKey.ValueString())
	if !m.PrivateKeyFile.IsNull() {
		b, err := os.ReadFile(m.PrivateKeyFile.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("private_key_file"), "Cannot read private key", err.Error())
			return
		}
		keyPEM = b
	}
	id, err := loadSSHIdentity(keyPEM, m.Passphrase.ValueString(), m.Comment.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid SSH private key", err.Error())
		return
	}
	m.PrivateKeyOpenSSH = types.StringValue(id.privateOpenSSH)
	m.PublicKey = types.StringValue(id.public)
	m.FingerprintSHA256 = types.StringValue(id.fingerprint)
	m.KeyType = types.StringValue(id.keyType)
	resp.Diagnostics.Append(resp.Result.Set(ctx, &m)...)
}

type sshIdentity struct {
	privateOpenSSH, public, fingerprint, keyType string
}

func loadSSHIdentity(keyPEM []byte, passphrase, comment string) (*sshIdentity, error) {
	raw, err := ssh.ParseRawPrivateKey(keyPEM)
	var missing *ssh.PassphraseMissingError
	switch {
	case errors.As(err, &missing):
		if passphrase == "" {
			return nil, fmt.Errorf("the key is encrypted; set passphrase")
		}
		raw, err = ssh.ParseRawPrivateKeyWithPassphrase(keyPEM, []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("decrypting key: %w", err)
		}
	case err != nil:
		return nil, err
	}
	if p, ok := raw.(*ed25519.PrivateKey); ok {
		raw = *p
	}
	signer, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(crypto.PrivateKey(raw), comment)
	if err != nil {
		return nil, fmt.Errorf("encoding OpenSSH key: %w", err)
	}
	pub := signer.PublicKey()
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if comment != "" {
		authorized += " " + comment
	}
	return &sshIdentity{
		privateOpenSSH: string(pem.EncodeToMemory(block)),
		public:         authorized,
		fingerprint:    ssh.FingerprintSHA256(pub),
		keyType:        pub.Type(),
	}, nil
}
