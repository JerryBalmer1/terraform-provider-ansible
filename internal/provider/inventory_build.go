package provider

import (
	"context"
	"fmt"
	"maps"
	"os"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/JerryBalmer1/terraform-provider-ansible/internal/inventory"
)

// inventorySource is one entry of ansible_inventory.sources.
type inventorySource struct {
	Path    string
	Content string
	Format  string
}

// managedInventoryInput is the decoded input of the ansible_inventory resource.
type managedInventoryInput struct {
	Sources     []inventorySource
	Variables   map[string]any
	Groups      attr.Value // Dynamic: list/tuple/set of string | object
	Hosts       attr.Value
	Memberships attr.Value
}

// buildResult is the outcome of building an inventory.
type buildResult struct {
	Inventory *inventory.Inventory
	// SecretHosts lists hosts whose *_wo_version is set: they declare a
	// write-only secret that cannot be rendered.
	SecretHosts []string
}

// buildManagedInventory merges, in order: sources (in list order), group
// objects, host objects, memberships and finally `variables` as group "all"
// variables. Later layers win per variable key; membership edges are unioned.
// Returns errUnknownValue if a needed input is not yet known.
func buildManagedInventory(ctx context.Context, in managedInventoryInput) (*buildResult, error) {
	inv := inventory.New()
	for i, s := range in.Sources {
		content := s.Content
		if s.Path != "" {
			b, err := os.ReadFile(s.Path)
			if err != nil {
				return nil, fmt.Errorf("sources[%d]: %w", i, err)
			}
			content = string(b)
		}
		parsed, err := inventory.Parse(content, s.Format)
		if err != nil {
			return nil, fmt.Errorf("sources[%d]: %w", i, err)
		}
		if err := inv.Merge(parsed); err != nil {
			return nil, fmt.Errorf("sources[%d]: %w", i, err)
		}
	}

	groups, err := dynamicElements(ctx, in.Groups)
	if err != nil {
		return nil, fmt.Errorf("groups: %w", err)
	}
	for i, g := range groups {
		if err := addGroupElement(ctx, inv, g); err != nil {
			return nil, fmt.Errorf("groups[%d]: %w", i, err)
		}
	}

	hosts, err := dynamicElements(ctx, in.Hosts)
	if err != nil {
		return nil, fmt.Errorf("hosts: %w", err)
	}
	res := &buildResult{Inventory: inv}
	seen := map[string]bool{}
	for i, h := range hosts {
		name, secret, err := addHostElement(ctx, inv, h)
		if err != nil {
			return nil, fmt.Errorf("hosts[%d]: %w", i, err)
		}
		if seen[name] {
			return nil, fmt.Errorf("hosts[%d]: host %q is listed more than once", i, name)
		}
		seen[name] = true
		if secret {
			res.SecretHosts = append(res.SecretHosts, name)
		}
	}

	members, err := dynamicElements(ctx, in.Memberships)
	if err != nil {
		return nil, fmt.Errorf("group_memberships: %w", err)
	}
	for i, m := range members {
		if err := addMembershipElement(inv, m); err != nil {
			return nil, fmt.Errorf("group_memberships[%d]: %w", i, err)
		}
	}

	if len(in.Variables) > 0 {
		maps.Copy(inv.Group(inventory.GroupAll).Vars, in.Variables)
	}
	if err := inv.Validate(); err != nil {
		return nil, err
	}
	sort.Strings(res.SecretHosts)
	return res, nil
}

// dynamicElements returns the elements of a list/tuple/set Dynamic, or nil
// for null. Elements are left as tftypes values so that unknown attributes
// the builder does not read (such as a not-yet-computed `id`) do not make the
// whole inventory unknown.
func dynamicElements(ctx context.Context, v attr.Value) ([]tftypes.Value, error) {
	if v == nil {
		return nil, nil
	}
	tv, err := v.ToTerraformValue(ctx)
	if err != nil {
		return nil, err
	}
	if !tv.IsKnown() {
		return nil, errUnknownValue
	}
	if tv.IsNull() {
		return nil, nil
	}
	t := tv.Type()
	if !t.Is(tftypes.List{}) && !t.Is(tftypes.Tuple{}) && !t.Is(tftypes.Set{}) {
		return nil, fmt.Errorf("must be a list, got %s", t)
	}
	var elems []tftypes.Value
	if err := tv.As(&elems); err != nil {
		return nil, err
	}
	return elems, nil
}

// objectFields returns the attributes of an object/map element, or ok=false
// if the element is a string (a bare name).
func objectFields(v tftypes.Value) (fields map[string]tftypes.Value, name string, isName bool, err error) {
	if !v.IsKnown() {
		return nil, "", false, errUnknownValue
	}
	if v.IsNull() {
		return nil, "", false, fmt.Errorf("element is null")
	}
	if v.Type().Is(tftypes.String) {
		var s string
		if err := v.As(&s); err != nil {
			return nil, "", false, err
		}
		if s == "" {
			return nil, "", false, fmt.Errorf("name must not be empty")
		}
		return nil, s, true, nil
	}
	if !v.Type().Is(tftypes.Object{}) && !v.Type().Is(tftypes.Map{}) {
		return nil, "", false, fmt.Errorf("element must be a name string or an object, got %s", v.Type())
	}
	if err := v.As(&fields); err != nil {
		return nil, "", false, err
	}
	return fields, "", false, nil
}

func field(fields map[string]tftypes.Value, key string) (any, error) {
	v, ok := fields[key]
	if !ok {
		return nil, nil
	}
	return tfToGo(v)
}

func stringField(fields map[string]tftypes.Value, key string, required bool) (string, error) {
	g, err := field(fields, key)
	if err != nil {
		return "", err
	}
	if g == nil {
		if required {
			return "", fmt.Errorf("%q is required", key)
		}
		return "", nil
	}
	s, ok := g.(string)
	if !ok {
		return "", fmt.Errorf("%q must be a string", key)
	}
	if required && s == "" {
		return "", fmt.Errorf("%q must not be empty", key)
	}
	return s, nil
}

func stringsField(fields map[string]tftypes.Value, key string) ([]string, error) {
	g, err := field(fields, key)
	if err != nil {
		return nil, err
	}
	s, err := anyToStrings(g)
	if err != nil {
		return nil, fmt.Errorf("%q: %w", key, err)
	}
	return s, nil
}

func varsField(fields map[string]tftypes.Value, key string) (map[string]any, error) {
	g, err := field(fields, key)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return map[string]any{}, nil
	}
	m, ok := g.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%q must be an object", key)
	}
	return m, nil
}

func addGroupElement(_ context.Context, inv *inventory.Inventory, v tftypes.Value) error {
	fields, name, isName, err := objectFields(v)
	if err != nil {
		return err
	}
	if isName {
		inv.Group(name)
		return nil
	}
	if name, err = stringField(fields, "name", true); err != nil {
		return err
	}
	vars, err := varsField(fields, "variables")
	if err != nil {
		return err
	}
	children, err := stringsField(fields, "children")
	if err != nil {
		return err
	}
	hosts, err := stringsField(fields, "hosts")
	if err != nil {
		return err
	}
	maps.Copy(inv.Group(name).Vars, vars)
	for _, c := range children {
		if err := inv.AddChild(name, c); err != nil {
			return err
		}
	}
	for _, h := range hosts {
		inv.AddHostToGroup(h, name)
	}
	return nil
}

// addHostElement adds one host and reports whether it declares a write-only
// secret (any *_wo_version set).
func addHostElement(_ context.Context, inv *inventory.Inventory, v tftypes.Value) (string, bool, error) {
	fields, name, isName, err := objectFields(v)
	if err != nil {
		return "", false, err
	}
	if isName {
		inv.Host(name)
		return name, false, nil
	}
	if name, err = stringField(fields, "name", true); err != nil {
		return "", false, err
	}
	user, err := varsField(fields, "variables")
	if err != nil {
		return "", false, err
	}
	cg, err := field(fields, "connection_options")
	if err != nil {
		return "", false, err
	}
	conn, err := connectionFromGo(cg)
	if err != nil {
		return "", false, fmt.Errorf("host %q: %w", name, err)
	}
	vars, err := hostVars(user, conn)
	if err != nil {
		return "", false, fmt.Errorf("host %q: %w", name, err)
	}
	groups, err := stringsField(fields, "groups")
	if err != nil {
		return "", false, err
	}
	maps.Copy(inv.Host(name).Vars, vars)
	for _, g := range groups {
		inv.AddHostToGroup(name, g)
	}
	secret := false
	for _, k := range []string{"password_wo_version", "private_key_wo_version", "become_password_wo_version"} {
		if s, err := stringField(fields, k, false); err == nil && s != "" {
			secret = true
		}
	}
	return name, secret, nil
}

func addMembershipElement(inv *inventory.Inventory, v tftypes.Value) error {
	fields, _, isName, err := objectFields(v)
	if err != nil {
		return err
	}
	if isName {
		return fmt.Errorf("must be an object with `group` and `hosts` (for example an ansible_group_membership resource)")
	}
	group, err := stringField(fields, "group", true)
	if err != nil {
		return err
	}
	hosts, err := stringsField(fields, "hosts")
	if err != nil {
		return err
	}
	inv.Group(group)
	for _, h := range hosts {
		inv.AddHostToGroup(h, group)
	}
	return nil
}
