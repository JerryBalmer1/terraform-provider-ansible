package provider

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory"
	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory/vault"
)

var _ ephemeral.EphemeralResource = (*vaultEphemeral)(nil)

// NewVaultEphemeral returns the ansible_vault ephemeral resource.
func NewVaultEphemeral() ephemeral.EphemeralResource { return &vaultEphemeral{} }

type vaultEphemeral struct{}

type vaultModel struct {
	VaultFile         types.String  `tfsdk:"vault_file"`
	VaultPassword     types.String  `tfsdk:"vault_password"`
	VaultPasswordFile types.String  `tfsdk:"vault_password_file"`
	VaultID           types.String  `tfsdk:"vault_id"`
	YAML              types.String  `tfsdk:"yaml"`
	Data              types.Dynamic `tfsdk:"data"`
}

const vaultEngineNote = "Decryption is pure Go (Ansible Vault 1.1 and 1.2, AES256): no `ansible-vault` binary is run and " +
	"neither the password nor the plaintext is written to disk. Nothing is stored in plan or state."

// vaultPasswordAttributes returns the shared password attributes (names as in
// ansible/ansible v1.5.0).
func vaultPasswordAttributes() map[string]schema.Attribute {
	oneOf := []validator.String{
		stringvalidator.ExactlyOneOf(path.MatchRoot("vault_password"), path.MatchRoot("vault_password_file")),
	}
	return map[string]schema.Attribute{
		"vault_password": schema.StringAttribute{
			Optional:            true,
			Sensitive:           true,
			MarkdownDescription: "Vault password. Exactly one of `vault_password` or `vault_password_file` is required.",
			Validators:          oneOf,
		},
		"vault_password_file": schema.StringAttribute{
			Optional:  true,
			Sensitive: true,
			MarkdownDescription: "Path to a file holding the vault password; surrounding whitespace is stripped, as ansible does. " +
				"Executable password scripts are **not** run (the file is read as data).",
			Validators: oneOf,
		},
		"vault_id": schema.StringAttribute{
			Optional: true,
			MarkdownDescription: "Vault ID label. Informational: as with ansible and a single secret, the password is tried " +
				"whatever label a `1.2` header carries.",
		},
	}
}

func (e *vaultEphemeral) Metadata(_ context.Context, req ephemeral.MetadataRequest, resp *ephemeral.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vault"
}

func (e *vaultEphemeral) Schema(_ context.Context, _ ephemeral.SchemaRequest, resp *ephemeral.SchemaResponse) {
	attrs := vaultPasswordAttributes()
	attrs["vault_file"] = schema.StringAttribute{
		Required:            true,
		MarkdownDescription: "Path to an `ansible-vault` encrypted file.",
	}
	attrs["yaml"] = schema.StringAttribute{
		Computed:            true,
		Sensitive:           true,
		MarkdownDescription: "Decrypted file content (named `yaml` as in `ansible/ansible`; returned verbatim whatever the format).",
	}
	attrs["data"] = schema.DynamicAttribute{
		Computed:            true,
		Sensitive:           true,
		MarkdownDescription: "The decrypted content parsed as YAML (JSON included), or null if it does not parse.",
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Decrypts an Ansible Vault file in memory. " + vaultEngineNote,
		Attributes:          attrs,
	}
}

func resolveVaultPassword(password, passwordFile types.String) ([]byte, error) {
	if !password.IsNull() {
		if password.ValueString() == "" {
			return nil, vault.ErrEmptyPassword
		}
		return []byte(password.ValueString()), nil
	}
	b, err := os.ReadFile(passwordFile.ValueString())
	if err != nil {
		return nil, fmt.Errorf("reading vault_password_file: %w", err)
	}
	pw := vault.ReadPasswordFile(b)
	if len(pw) == 0 {
		return nil, fmt.Errorf("vault_password_file is empty")
	}
	return pw, nil
}

func vaultErrorSummary(err error) string {
	if errors.Is(err, vault.ErrHMAC) {
		return "Wrong vault password"
	}
	return "Cannot decrypt vault"
}

func (e *vaultEphemeral) Open(ctx context.Context, req ephemeral.OpenRequest, resp *ephemeral.OpenResponse) {
	var m vaultModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pw, err := resolveVaultPassword(m.VaultPassword, m.VaultPasswordFile)
	if err != nil {
		resp.Diagnostics.AddError("Invalid vault password", err.Error())
		return
	}
	ct, err := os.ReadFile(m.VaultFile.ValueString())
	if err != nil {
		resp.Diagnostics.AddAttributeError(path.Root("vault_file"), "Cannot read vault file", err.Error())
		return
	}
	pt, err := vault.Decrypt(ct, pw)
	if err != nil {
		resp.Diagnostics.AddError(vaultErrorSummary(err), fmt.Sprintf("%s: %v", m.VaultFile.ValueString(), err))
		return
	}
	m.YAML = types.StringValue(string(pt))
	m.Data = types.DynamicNull()
	if v, err := inventory.ParseYAMLValue(string(pt)); err == nil && v != nil {
		if d, err := goToDynamic(v); err == nil {
			m.Data = d
		}
	}
	resp.Diagnostics.Append(resp.Result.Set(ctx, &m)...)
}
