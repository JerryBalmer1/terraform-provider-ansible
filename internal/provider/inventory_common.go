package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory"
)

// ---------------------------------------------------------------------------
// variables validator (object or map at the top level)

type variablesObjectValidator struct{}

var _ validator.Dynamic = variablesObjectValidator{}

func (variablesObjectValidator) Description(context.Context) string {
	return "value must be an object or map"
}

func (v variablesObjectValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (variablesObjectValidator) ValidateDynamic(_ context.Context, req validator.DynamicRequest, resp *validator.DynamicResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || req.ConfigValue.IsUnderlyingValueNull() || req.ConfigValue.IsUnderlyingValueUnknown() {
		return
	}
	switch req.ConfigValue.UnderlyingValue().(type) {
	case basetypes.ObjectValue, basetypes.MapValue:
	default:
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid variables value",
			fmt.Sprintf("variables must be an object such as { key = \"value\" }, got %s.", req.ConfigValue.UnderlyingValue().Type(context.Background())))
	}
}

// ---------------------------------------------------------------------------
// connection block

const connectionDescription = "Typed connection settings rendered into `ansible_*` inventory variables " +
	"(for example `type = \"psrp\"` becomes `ansible_connection: psrp`). A variable set here must not also appear in " +
	"`variables`. Not read by the `cloud.terraform.terraform_provider` inventory plugin, which only sees `variables`."

func connectionAttrTypes() map[string]attr.Type {
	return map[string]attr.Type{
		"type":            types.StringType,
		"windows":         types.BoolType,
		"host":            types.StringType,
		"port":            types.Int64Type,
		"user":            types.StringType,
		"auth":            types.StringType,
		"cert_validation": types.StringType,
		"protocol":        types.StringType,
		"transport":       types.StringType,
		"common_args":     types.StringType,
		"shell_type":      types.StringType,
		"container":       types.StringType,
		"become":          types.BoolType,
		"become_method":   types.StringType,
		"become_user":     types.StringType,
	}
}

func connectionSchemaAttribute() schema.SingleNestedAttribute {
	str := func(desc string, v ...validator.String) schema.StringAttribute {
		return schema.StringAttribute{Optional: true, MarkdownDescription: desc, Validators: v}
	}
	return schema.SingleNestedAttribute{
		Optional:            true,
		MarkdownDescription: connectionDescription,
		Attributes: map[string]schema.Attribute{
			"type": str("Connection type: `psrp`, `ssh`, `winrm`, `docker` or `local` (rendered as `ansible_connection`; "+
				"`docker` becomes `community.docker.docker`). When unset, `psrp` is used if `windows = true` and `ssh` otherwise. "+
				"Windows preference order is psrp > ssh > winrm: psrp is the most capable Windows transport, OpenSSH "+
				"(Windows Server 2022+/OpenSSH 7.9+) is second, and winrm is legacy. Only the first choice is automatic.",
				stringvalidator.OneOf(inventory.ConnectionTypes...)),
			"windows": schema.BoolAttribute{Optional: true, MarkdownDescription: "The target runs Windows. Selects `psrp` when " +
				"`type` is unset, and sets `ansible_shell_type: powershell` for `type = \"ssh\"` unless `shell_type` is set."},
			"host": str("Address to connect to (`ansible_host`) when it differs from the inventory name. Not valid for `docker` (use `container`) or `local`."),
			"port": schema.Int64Attribute{Optional: true, MarkdownDescription: "Port (`ansible_port`). Not valid for `docker` or `local`."},
			"user": str("Remote user (`ansible_user`). Not valid for `local`."),
			"auth": str("psrp only: authentication (`ansible_psrp_auth`), e.g. `negotiate`, `kerberos`, `ntlm`, `credssp`, `basic`, `certificate`."),
			"cert_validation": str("psrp/winrm: `validate` or `ignore` (`ansible_psrp_cert_validation` / `ansible_winrm_server_cert_validation`).",
				stringvalidator.OneOf("validate", "ignore")),
			"protocol": str("psrp/winrm: `http` or `https` (`ansible_psrp_protocol` / `ansible_winrm_scheme`).",
				stringvalidator.OneOf("http", "https")),
			"transport":     str("winrm only: transport (`ansible_winrm_transport`), e.g. `ntlm`, `kerberos`, `credssp`, `basic`, `certificate`."),
			"common_args":   str("ssh only: extra arguments for ssh, scp and sftp (`ansible_ssh_common_args`)."),
			"shell_type":    str("ssh only: remote shell type (`ansible_shell_type`), e.g. `powershell` or `cmd` for Windows OpenSSH."),
			"container":     str("docker only: container name or ID (rendered as `ansible_host`). Defaults to the host name."),
			"become":        schema.BoolAttribute{Optional: true, MarkdownDescription: "Privilege escalation (`ansible_become`)."},
			"become_method": str("Become method (`ansible_become_method`), e.g. `sudo` or `runas`."),
			"become_user":   str("Become user (`ansible_become_user`)."),
		},
	}
}

// connectionFromGo converts a decoded connection object into the inventory
// model. nil means no connection block.
func connectionFromGo(g any) (*inventory.Connection, error) {
	if g == nil {
		return nil, nil
	}
	m, ok := g.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("connection_options must be an object, got %T", g)
	}
	var c inventory.Connection
	var errs []string
	str := func(k string) string {
		switch v := m[k].(type) {
		case nil:
			return ""
		case string:
			return v
		default:
			errs = append(errs, fmt.Sprintf("connection_options.%s must be a string", k))
			return ""
		}
	}
	boolp := func(k string) *bool {
		switch v := m[k].(type) {
		case nil:
			return nil
		case bool:
			return &v
		default:
			errs = append(errs, fmt.Sprintf("connection_options.%s must be a bool", k))
			return nil
		}
	}
	c.Type = str("type")
	c.Windows = boolp("windows")
	c.Host = str("host")
	switch v := m["port"].(type) {
	case nil:
	case int64:
		c.Port = &v
	default:
		errs = append(errs, "connection_options.port must be a whole number")
	}
	c.User = str("user")
	c.Auth = str("auth")
	c.CertValidation = str("cert_validation")
	c.Protocol = str("protocol")
	c.Transport = str("transport")
	c.CommonArgs = str("common_args")
	c.ShellType = str("shell_type")
	c.Container = str("container")
	c.Become = boolp("become")
	c.BecomeMethod = str("become_method")
	c.BecomeUser = str("become_user")
	if len(errs) > 0 {
		return nil, fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return &c, nil
}

// hostVars computes a host's full inventory variables: user variables plus
// connection-derived ansible_* variables (a key set by both is an error).
func hostVars(user map[string]any, conn *inventory.Connection) (map[string]any, error) {
	if conn == nil {
		return user, nil
	}
	cv, err := conn.Vars()
	if err != nil {
		return nil, err
	}
	return inventory.MergeHostVars(user, cv)
}

// nameValidators rejects empty names (upstream #53/#66 produced "Root
// resource was present, but now absent" for empty names).
func nameValidators() []validator.String {
	return []validator.String{stringvalidator.LengthAtLeast(1)}
}

// splitImportID parses "name" or "inventory/name".
func splitImportID(id string) (inv, name string) {
	if i := strings.Index(id, "/"); i >= 0 {
		return id[:i], id[i+1:]
	}
	return "", id
}
