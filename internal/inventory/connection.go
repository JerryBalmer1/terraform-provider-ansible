package inventory

import (
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Connection types accepted by ansible_host.connection_options.type.
const (
	ConnPSRP   = "psrp"
	ConnSSH    = "ssh"
	ConnWinRM  = "winrm"
	ConnDocker = "docker"
	ConnLocal  = "local"
)

// ConnectionTypes lists the accepted connection types in Windows preference
// order first (psrp, ssh, winrm), then the rest.
var ConnectionTypes = []string{ConnPSRP, ConnSSH, ConnWinRM, ConnDocker, ConnLocal}

// connectionPlugin maps a connection type to its ansible_connection value.
var connectionPlugin = map[string]string{
	ConnPSRP:   "psrp",
	ConnSSH:    "ssh",
	ConnWinRM:  "winrm",
	ConnDocker: "community.docker.docker",
	ConnLocal:  "local",
}

// Connection is the typed connection block of ansible_host. Empty strings and
// nil pointers mean "unset" (nothing rendered).
type Connection struct {
	Type    string
	Windows *bool
	Host    string
	Port    *int64
	User    string

	// psrp
	Auth string
	// psrp and winrm
	CertValidation string // "validate" | "ignore"
	Protocol       string // "http" | "https"
	// winrm
	Transport string
	// ssh
	CommonArgs string
	ShellType  string
	// docker
	Container string

	Become       *bool
	BecomeMethod string
	BecomeUser   string
}

// ResolvedType returns the effective connection type: Type when set,
// otherwise psrp for Windows hosts and ssh for everything else.
//
// Windows preference is psrp > ssh > winrm: psrp (PowerShell Remoting over
// WinRM via pypsrp) is the most capable Windows transport; OpenSSH is the
// second choice (Server 2022+/OpenSSH >= 7.9, shell_type powershell);
// winrm (pywinrm) is legacy. Only the first choice is applied
// automatically; pick the others explicitly with `type`.
func (c Connection) ResolvedType() string {
	if c.Type != "" {
		return c.Type
	}
	if c.Windows != nil && *c.Windows {
		return ConnPSRP
	}
	return ConnSSH
}

// Validate checks that type-specific fields are only set for their type.
func (c Connection) Validate() error {
	t := c.ResolvedType()
	if !slices.Contains(ConnectionTypes, t) {
		return fmt.Errorf("connection_options.type %q is not one of %s", t, strings.Join(ConnectionTypes, ", "))
	}
	allowed := func(field, val string, types ...string) error {
		if val != "" && !slices.Contains(types, t) {
			return fmt.Errorf("connection_options.%s is only valid for type %s (type is %s)", field, strings.Join(types, " or "), t)
		}
		return nil
	}
	var errs []string
	for _, err := range []error{
		allowed("auth", c.Auth, ConnPSRP),
		allowed("cert_validation", c.CertValidation, ConnPSRP, ConnWinRM),
		allowed("protocol", c.Protocol, ConnPSRP, ConnWinRM),
		allowed("transport", c.Transport, ConnWinRM),
		allowed("common_args", c.CommonArgs, ConnSSH),
		allowed("shell_type", c.ShellType, ConnSSH),
		allowed("container", c.Container, ConnDocker),
		allowed("host", c.Host, ConnPSRP, ConnSSH, ConnWinRM),
	} {
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	if c.Port != nil && (t == ConnLocal || t == ConnDocker) {
		errs = append(errs, fmt.Sprintf("connection_options.port is not valid for type %s", t))
	}
	if c.User != "" && t == ConnLocal {
		errs = append(errs, "connection_options.user is not valid for type local")
	}
	if c.Port != nil && (*c.Port < 1 || *c.Port > 65535) {
		errs = append(errs, fmt.Sprintf("connection_options.port %d is out of range 1-65535", *c.Port))
	}
	if v := c.CertValidation; v != "" && v != "validate" && v != "ignore" {
		errs = append(errs, fmt.Sprintf("connection_options.cert_validation must be validate or ignore, got %q", v))
	}
	if v := c.Protocol; v != "" && v != "http" && v != "https" {
		errs = append(errs, fmt.Sprintf("connection_options.protocol must be http or https, got %q", v))
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// Vars renders the connection as ansible_* inventory variables.
func (c Connection) Vars() (map[string]any, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	t := c.ResolvedType()
	v := map[string]any{"ansible_connection": connectionPlugin[t]}
	set := func(k, val string) {
		if val != "" {
			v[k] = val
		}
	}
	set("ansible_host", c.Host)
	if c.Port != nil {
		v["ansible_port"] = *c.Port
	}
	set("ansible_user", c.User)
	switch t {
	case ConnPSRP:
		set("ansible_psrp_auth", c.Auth)
		set("ansible_psrp_cert_validation", c.CertValidation)
		set("ansible_psrp_protocol", c.Protocol)
	case ConnWinRM:
		set("ansible_winrm_transport", c.Transport)
		set("ansible_winrm_server_cert_validation", c.CertValidation)
		set("ansible_winrm_scheme", c.Protocol)
	case ConnSSH:
		set("ansible_ssh_common_args", c.CommonArgs)
		if c.ShellType != "" {
			v["ansible_shell_type"] = c.ShellType
		} else if c.Windows != nil && *c.Windows {
			v["ansible_shell_type"] = "powershell"
		}
	case ConnDocker:
		set("ansible_host", c.Container)
	}
	if c.Become != nil {
		v["ansible_become"] = *c.Become
	}
	set("ansible_become_method", c.BecomeMethod)
	set("ansible_become_user", c.BecomeUser)
	return v, nil
}

// MergeHostVars merges connection-derived variables into user variables.
// A key present in both is an error, so the two sources never silently
// disagree.
func MergeHostVars(user, conn map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(user)+len(conn))
	var clash []string
	for k, val := range user {
		out[k] = val
	}
	for k, val := range conn {
		if _, ok := user[k]; ok {
			clash = append(clash, k)
			continue
		}
		out[k] = val
	}
	if len(clash) > 0 {
		sort.Strings(clash)
		return nil, fmt.Errorf("variables %s are also set by connection_options; set each in one place only", strings.Join(clash, ", "))
	}
	return out, nil
}
