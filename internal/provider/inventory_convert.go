package provider

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// errUnknownValue signals that a value (or part of it) is unknown at plan
// time; callers then plan their computed outputs as unknown.
var errUnknownValue = errors.New("value is not yet known")

// attrToGo converts any framework value (including Dynamic) into the plain Go
// model used by internal/inventory: nil, string, bool, int64, float64, []any,
// map[string]any. It returns errUnknownValue if any part is unknown.
func attrToGo(ctx context.Context, v attr.Value) (any, error) {
	if v == nil {
		return nil, nil
	}
	tv, err := v.ToTerraformValue(ctx)
	if err != nil {
		return nil, err
	}
	return tfToGo(tv)
}

func tfToGo(v tftypes.Value) (any, error) {
	if !v.IsKnown() {
		return nil, errUnknownValue
	}
	if v.IsNull() {
		return nil, nil
	}
	typ := v.Type()
	switch {
	case typ.Is(tftypes.String):
		var s string
		err := v.As(&s)
		return s, err
	case typ.Is(tftypes.Bool):
		var b bool
		err := v.As(&b)
		return b, err
	case typ.Is(tftypes.Number):
		var f big.Float
		if err := v.As(&f); err != nil {
			return nil, err
		}
		if f.IsInt() {
			if i, acc := f.Int64(); acc == big.Exact {
				return i, nil
			}
		}
		x, _ := f.Float64()
		return x, nil
	case typ.Is(tftypes.List{}), typ.Is(tftypes.Set{}), typ.Is(tftypes.Tuple{}):
		var elems []tftypes.Value
		if err := v.As(&elems); err != nil {
			return nil, err
		}
		out := make([]any, 0, len(elems))
		for _, e := range elems {
			g, err := tfToGo(e)
			if err != nil {
				return nil, err
			}
			out = append(out, g)
		}
		return out, nil
	case typ.Is(tftypes.Map{}), typ.Is(tftypes.Object{}):
		var elems map[string]tftypes.Value
		if err := v.As(&elems); err != nil {
			return nil, err
		}
		out := make(map[string]any, len(elems))
		for k, e := range elems {
			g, err := tfToGo(e)
			if err != nil {
				return nil, err
			}
			out[k] = g
		}
		return out, nil
	case typ.Is(tftypes.DynamicPseudoType):
		return nil, fmt.Errorf("unexpected dynamic pseudo-type value")
	}
	return nil, fmt.Errorf("unsupported value type %s", typ)
}

// goToAttr converts the plain Go model into a framework value. Lists become
// tuples and maps become objects so heterogeneous content keeps its types;
// wrap the result in types.DynamicValue for Dynamic attributes.
func goToAttr(v any) (attr.Value, error) {
	switch x := v.(type) {
	case nil:
		// A null string, not a null of DynamicPseudoType: nested values must
		// have concrete types to round-trip through state.
		return types.StringNull(), nil
	case string:
		return types.StringValue(x), nil
	case bool:
		return types.BoolValue(x), nil
	case int:
		return types.NumberValue(new(big.Float).SetInt64(int64(x))), nil
	case int64:
		return types.NumberValue(new(big.Float).SetInt64(x)), nil
	case float64:
		return types.NumberValue(big.NewFloat(x)), nil
	case []string:
		a := make([]any, len(x))
		for i, s := range x {
			a[i] = s
		}
		return goToAttr(a)
	case []any:
		elems := make([]attr.Value, 0, len(x))
		typs := make([]attr.Type, 0, len(x))
		for _, e := range x {
			av, err := goToAttr(e)
			if err != nil {
				return nil, err
			}
			elems = append(elems, av)
			typs = append(typs, av.Type(context.Background()))
		}
		tv, diags := types.TupleValue(typs, elems)
		if diags.HasError() {
			return nil, fmt.Errorf("building tuple: %v", diags)
		}
		return tv, nil
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		attrs := make(map[string]attr.Value, len(x))
		typs := make(map[string]attr.Type, len(x))
		for _, k := range keys {
			av, err := goToAttr(x[k])
			if err != nil {
				return nil, err
			}
			attrs[k] = av
			typs[k] = av.Type(context.Background())
		}
		ov, diags := types.ObjectValue(typs, attrs)
		if diags.HasError() {
			return nil, fmt.Errorf("building object: %v", diags)
		}
		return ov, nil
	}
	return nil, fmt.Errorf("cannot convert %T to a Terraform value", v)
}

// goToDynamic converts the plain Go model into a types.Dynamic.
func goToDynamic(v any) (types.Dynamic, error) {
	if v == nil {
		return types.DynamicNull(), nil
	}
	av, err := goToAttr(v)
	if err != nil {
		return types.DynamicNull(), err
	}
	return types.DynamicValue(av), nil
}

// dynamicToVars converts an object/map Dynamic into a variables map.
func dynamicToVars(ctx context.Context, d types.Dynamic) (map[string]any, error) {
	if d.IsNull() {
		return map[string]any{}, nil
	}
	if d.IsUnknown() || d.IsUnderlyingValueUnknown() {
		return nil, errUnknownValue
	}
	g, err := attrToGo(ctx, d)
	if err != nil {
		return nil, err
	}
	if g == nil {
		return map[string]any{}, nil
	}
	m, ok := g.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("variables must be an object or map, got %T", g)
	}
	return m, nil
}

func anyToStrings(g any) ([]string, error) {
	if g == nil {
		return nil, nil
	}
	l, ok := g.([]any)
	if !ok {
		return nil, fmt.Errorf("expected a list of strings, got %T", g)
	}
	out := make([]string, 0, len(l))
	for _, e := range l {
		s, ok := e.(string)
		if !ok {
			return nil, fmt.Errorf("expected a list of strings, found %T", e)
		}
		out = append(out, s)
	}
	return out, nil
}
