package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory/vault"
)

var _ ephemeral.EphemeralResource = (*vaultStringEphemeral)(nil)

// NewVaultStringEphemeral returns the ansible_vault_string ephemeral resource.
func NewVaultStringEphemeral() ephemeral.EphemeralResource { return &vaultStringEphemeral{} }

type vaultStringEphemeral struct{}

type vaultStringModel struct {
	Content           types.String `tfsdk:"content"`
	VaultPassword     types.String `tfsdk:"vault_password"`
	VaultPasswordFile types.String `tfsdk:"vault_password_file"`
	VaultID           types.String `tfsdk:"vault_id"`
	Plaintext         types.String `tfsdk:"plaintext"`
}

func (e *vaultStringEphemeral) Metadata(_ context.Context, req ephemeral.MetadataRequest, resp *ephemeral.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_vault_string"
}

func (e *vaultStringEphemeral) Schema(_ context.Context, _ ephemeral.SchemaRequest, resp *ephemeral.SchemaResponse) {
	attrs := vaultPasswordAttributes()
	attrs["content"] = schema.StringAttribute{
		Required: true,
		MarkdownDescription: "Encrypted string starting with `$ANSIBLE_VAULT;`. A pasted `!vault |` block from " +
			"`ansible-vault encrypt_string` is accepted as is (tag and indentation are stripped).",
	}
	attrs["plaintext"] = schema.StringAttribute{
		Computed:            true,
		Sensitive:           true,
		MarkdownDescription: "Decrypted plaintext.",
	}
	resp.Schema = schema.Schema{
		MarkdownDescription: "Decrypts an inline Ansible Vault string in memory. " + vaultEngineNote,
		Attributes:          attrs,
	}
}

func (e *vaultStringEphemeral) Open(ctx context.Context, req ephemeral.OpenRequest, resp *ephemeral.OpenResponse) {
	var m vaultStringModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}
	pw, err := resolveVaultPassword(m.VaultPassword, m.VaultPasswordFile)
	if err != nil {
		resp.Diagnostics.AddError("Invalid vault password", err.Error())
		return
	}
	pt, err := vault.Decrypt([]byte(m.Content.ValueString()), pw)
	if err != nil {
		resp.Diagnostics.AddError(vaultErrorSummary(err), err.Error())
		return
	}
	m.Plaintext = types.StringValue(string(pt))
	resp.Diagnostics.Append(resp.Result.Set(ctx, &m)...)
}
