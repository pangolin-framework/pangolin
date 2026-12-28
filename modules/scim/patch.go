package scim

import (
	"fmt"
	"strings"
)

// ApplyUserPatch applies RFC 7644 PATCH operations to u with native support
// for Microsoft Entra ID and Okta quirks:
//  1. Case-insensitive op values ("Replace", "Add", "Remove").
//  2. String boolean coercion ("True"/"False" -> bool).
//  3. Path-less value maps containing dotted or enterprise URN keys.
//  4. Value-path filters such as emails[type eq "work"].value.
func ApplyUserPatch(u *UserResource, ops []PatchOperation) error {
	if u == nil {
		return ErrInvalid
	}
	for _, op := range ops {
		verb := strings.ToLower(strings.TrimSpace(op.Op))
		if verb != "add" && verb != "replace" && verb != "remove" {
			return fmt.Errorf("%w: unsupported patch op %q", ErrInvalidSyntax, op.Op)
		}
		path := strings.TrimSpace(op.Path)
		if path == "" {
			m, ok := op.Value.(map[string]any)
			if !ok {
				return fmt.Errorf("%w: path-less patch requires object value", ErrInvalidSyntax)
			}
			for k, v := range m {
				if err := setUserPath(u, verb, k, v); err != nil {
					return err
				}
			}
			continue
		}
		if err := setUserPath(u, verb, path, op.Value); err != nil {
			return err
		}
	}
	return nil
}

// ApplyGroupPatch applies RFC 7644 PATCH operations to g (including
// members[value eq "..."] removal and Entra ID/Okta case quirks).
func ApplyGroupPatch(g *GroupResource, ops []PatchOperation) error {
	if g == nil {
		return ErrInvalid
	}
	for _, op := range ops {
		verb := strings.ToLower(strings.TrimSpace(op.Op))
		if verb != "add" && verb != "replace" && verb != "remove" {
			return fmt.Errorf("%w: unsupported patch op %q", ErrInvalidSyntax, op.Op)
		}
		path := strings.TrimSpace(op.Path)
		if path == "" {
			m, ok := op.Value.(map[string]any)
			if !ok {
				return fmt.Errorf("%w: path-less patch requires object value", ErrInvalidSyntax)
			}
			for k, v := range m {
				if err := setGroupPath(g, verb, k, v); err != nil {
					return err
				}
			}
			continue
		}
		if err := setGroupPath(g, verb, path, op.Value); err != nil {
			return err
		}
	}
	return nil
}

func coerceBool(v any) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		switch strings.ToLower(strings.TrimSpace(x)) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
	}
	return false, fmt.Errorf("%w: expected boolean value, got %T", ErrInvalidSyntax, v)
}

func asString(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("%w: expected string value, got %T", ErrInvalidSyntax, v)
	}
	return s, nil
}

func stripPrefixCI(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

func setUserPath(u *UserResource, verb, rawPath string, val any) error {
	p := strings.TrimSpace(rawPath)
	// Strip core User URN prefix if present.
	p, _ = stripPrefixCI(p, SchemaUser+":")
	// Enterprise extension handling (either full URN map or URN:attr).
	if strings.EqualFold(p, SchemaEnterpriseUser) {
		if verb == "remove" {
			u.EnterpriseUser = nil
			return nil
		}
		m, ok := val.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: enterprise extension value must be object", ErrInvalidSyntax)
		}
		for k, v := range m {
			if err := setEnterpriseField(u, verb, k, v); err != nil {
				return err
			}
		}
		return nil
	}
	if rest, ok := stripPrefixCI(p, SchemaEnterpriseUser+":"); ok {
		return setEnterpriseField(u, verb, rest, val)
	}

	low := strings.ToLower(p)
	// Check filtered multi-valued email paths: emails[type eq "work"].value
	if strings.HasPrefix(low, "emails[") {
		return applyEmailFilterPatch(u, verb, p, val)
	}

	switch low {
	case "id":
		return fmt.Errorf("%w: attribute id is immutable", ErrMutability)
	case "username":
		if verb == "remove" {
			return fmt.Errorf("%w: userName cannot be removed", ErrInvalidSyntax)
		}
		s, err := asString(val)
		if err != nil || strings.TrimSpace(s) == "" {
			return fmt.Errorf("%w: invalid userName", ErrInvalidSyntax)
		}
		u.UserName = strings.TrimSpace(s)
	case "externalid":
		if verb == "remove" {
			u.ExternalID = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		u.ExternalID = s
	case "displayname":
		if verb == "remove" {
			u.DisplayName = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		u.DisplayName = s
	case "active":
		if verb == "remove" {
			f := false
			u.Active = &f
			return nil
		}
		b, err := coerceBool(val)
		if err != nil {
			return err
		}
		u.Active = &b
	case "name":
		if verb == "remove" {
			u.Name = NameValue{}
			return nil
		}
		m, ok := val.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: name must be object", ErrInvalidSyntax)
		}
		for k, v := range m {
			if err := setUserPath(u, verb, "name."+k, v); err != nil {
				return err
			}
		}
	case "name.formatted":
		if verb == "remove" {
			u.Name.Formatted = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		u.Name.Formatted = s
	case "name.givenname":
		if verb == "remove" {
			u.Name.GivenName = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		u.Name.GivenName = s
	case "name.familyname":
		if verb == "remove" {
			u.Name.FamilyName = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		u.Name.FamilyName = s
	case "emails":
		if verb == "remove" {
			u.Emails = nil
			return nil
		}
		list, err := decodeEmailList(val)
		if err != nil {
			return err
		}
		if verb == "add" {
			u.Emails = append(u.Emails, list...)
		} else {
			u.Emails = list
		}
	default:
		return fmt.Errorf("%w: unsupported user patch path %q", ErrInvalidSyntax, rawPath)
	}
	return nil
}

func setEnterpriseField(u *UserResource, verb, field string, val any) error {
	if u.EnterpriseUser == nil {
		if verb == "remove" {
			return nil
		}
		u.EnterpriseUser = &EnterpriseUser{}
	}
	eu := u.EnterpriseUser
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "employeenumber":
		if verb == "remove" {
			eu.EmployeeNumber = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		eu.EmployeeNumber = s
	case "costcenter":
		if verb == "remove" {
			eu.CostCenter = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		eu.CostCenter = s
	case "organization":
		if verb == "remove" {
			eu.Organization = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		eu.Organization = s
	case "division":
		if verb == "remove" {
			eu.Division = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		eu.Division = s
	case "department":
		if verb == "remove" {
			eu.Department = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		eu.Department = s
	case "manager":
		if verb == "remove" {
			eu.Manager = nil
			return nil
		}
		m, ok := val.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: manager must be object", ErrInvalidSyntax)
		}
		if verb == "replace" || eu.Manager == nil {
			eu.Manager = &ManagerRef{}
		}
		for k, mv := range m {
			switch strings.ToLower(k) {
			case "value":
				s, err := asString(mv)
				if err != nil {
					return err
				}
				eu.Manager.Value = s
			case "displayname":
				s, err := asString(mv)
				if err != nil {
					return err
				}
				eu.Manager.DisplayName = s
			}
		}
	case "manager.value":
		if verb == "remove" {
			if eu.Manager != nil {
				eu.Manager.Value = ""
			}
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		if eu.Manager == nil {
			eu.Manager = &ManagerRef{}
		}
		eu.Manager.Value = s
	case "manager.displayname":
		if verb == "remove" {
			if eu.Manager != nil {
				eu.Manager.DisplayName = ""
			}
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		if eu.Manager == nil {
			eu.Manager = &ManagerRef{}
		}
		eu.Manager.DisplayName = s
	default:
		return fmt.Errorf("%w: unsupported enterprise field %q", ErrInvalidSyntax, field)
	}
	return nil
}

func decodeEmailList(val any) ([]EmailValue, error) {
	items, ok := val.([]any)
	if !ok {
		if m, isMap := val.(map[string]any); isMap {
			items = []any{m}
		} else {
			return nil, fmt.Errorf("%w: emails must be array or object", ErrInvalidSyntax)
		}
	}
	out := make([]EmailValue, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: email entry must be object", ErrInvalidSyntax)
		}
		var ev EmailValue
		for k, v := range m {
			switch strings.ToLower(k) {
			case "value":
				s, err := asString(v)
				if err != nil {
					return nil, err
				}
				ev.Value = s
			case "type":
				s, err := asString(v)
				if err != nil {
					return nil, err
				}
				ev.Type = s
			case "primary":
				b, err := coerceBool(v)
				if err != nil {
					return nil, err
				}
				ev.Primary = b
			}
		}
		out = append(out, ev)
	}
	return out, nil
}

func parseBracketFilter(path string) (base, condAttr, condVal, subAttr string, ok bool) {
	lb := strings.IndexByte(path, '[')
	rb := strings.IndexByte(path, ']')
	if lb <= 0 || rb <= lb+1 {
		return "", "", "", "", false
	}
	base = strings.ToLower(path[:lb])
	inner := strings.TrimSpace(path[lb+1 : rb])
	if rb+1 < len(path) {
		rest := path[rb+1:]
		if !strings.HasPrefix(rest, ".") {
			return "", "", "", "", false
		}
		subAttr = strings.ToLower(rest[1:])
	}
	parts := strings.Fields(inner)
	if len(parts) < 3 || !strings.EqualFold(parts[1], "eq") {
		return "", "", "", "", false
	}
	condAttr = strings.ToLower(parts[0])
	condVal = strings.Join(parts[2:], " ")
	if len(condVal) >= 2 && condVal[0] == '"' && condVal[len(condVal)-1] == '"' {
		condVal = condVal[1 : len(condVal)-1]
	}
	return base, condAttr, condVal, subAttr, true
}

func applyEmailFilterPatch(u *UserResource, verb, path string, val any) error {
	_, condAttr, condVal, subAttr, ok := parseBracketFilter(path)
	if !ok || (condAttr != "type" && condAttr != "primary" && condAttr != "value") {
		return fmt.Errorf("%w: invalid email path filter %q", ErrInvalidSyntax, path)
	}
	matches := func(e EmailValue) bool {
		switch condAttr {
		case "type":
			return strings.EqualFold(e.Type, condVal)
		case "value":
			return strings.EqualFold(e.Value, condVal)
		case "primary":
			b, err := coerceBool(condVal)
			return err == nil && e.Primary == b
		default:
			return false
		}
	}
	if verb == "remove" && subAttr == "" {
		kept := make([]EmailValue, 0, len(u.Emails))
		for _, e := range u.Emails {
			if !matches(e) {
				kept = append(kept, e)
			}
		}
		u.Emails = kept
		return nil
	}
	if subAttr != "value" && subAttr != "type" && subAttr != "primary" {
		return fmt.Errorf("%w: unsupported email sub-attribute %q", ErrInvalidSyntax, subAttr)
	}
	found := false
	for i := range u.Emails {
		if !matches(u.Emails[i]) {
			continue
		}
		found = true
		if err := setEmailSub(&u.Emails[i], verb, subAttr, val); err != nil {
			return err
		}
	}
	if !found && verb != "remove" {
		var ne EmailValue
		if condAttr == "type" {
			ne.Type = condVal
		} else if condAttr == "primary" {
			if b, err := coerceBool(condVal); err == nil {
				ne.Primary = b
			}
		}
		if err := setEmailSub(&ne, verb, subAttr, val); err != nil {
			return err
		}
		u.Emails = append(u.Emails, ne)
	}
	return nil
}

func setEmailSub(e *EmailValue, verb, subAttr string, val any) error {
	switch subAttr {
	case "value":
		if verb == "remove" {
			e.Value = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		e.Value = s
	case "type":
		if verb == "remove" {
			e.Type = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		e.Type = s
	case "primary":
		if verb == "remove" {
			e.Primary = false
			return nil
		}
		b, err := coerceBool(val)
		if err != nil {
			return err
		}
		e.Primary = b
	}
	return nil
}

func setGroupPath(g *GroupResource, verb, rawPath string, val any) error {
	p, _ := stripPrefixCI(strings.TrimSpace(rawPath), SchemaGroup+":")
	low := strings.ToLower(p)
	if strings.HasPrefix(low, "members[") {
		_, condAttr, condVal, _, ok := parseBracketFilter(p)
		if !ok || condAttr != "value" {
			return fmt.Errorf("%w: invalid group member path filter %q", ErrInvalidSyntax, rawPath)
		}
		if verb == "remove" {
			kept := make([]GroupMember, 0, len(g.Members))
			for _, m := range g.Members {
				if m.Value != condVal {
					kept = append(kept, m)
				}
			}
			g.Members = kept
			return nil
		}
		return fmt.Errorf("%w: only remove is supported on filtered members path", ErrInvalidSyntax)
	}
	switch low {
	case "id":
		return fmt.Errorf("%w: attribute id is immutable", ErrMutability)
	case "displayname":
		if verb == "remove" {
			return fmt.Errorf("%w: displayName cannot be removed", ErrInvalidSyntax)
		}
		s, err := asString(val)
		if err != nil || strings.TrimSpace(s) == "" {
			return fmt.Errorf("%w: invalid displayName", ErrInvalidSyntax)
		}
		g.DisplayName = strings.TrimSpace(s)
	case "externalid":
		if verb == "remove" {
			g.ExternalID = ""
			return nil
		}
		s, err := asString(val)
		if err != nil {
			return err
		}
		g.ExternalID = s
	case "members":
		if verb == "remove" {
			if val == nil {
				g.Members = nil
				return nil
			}
			toRemove, err := decodeMemberList(val)
			if err != nil {
				return err
			}
			rem := map[string]struct{}{}
			for _, m := range toRemove {
				rem[m.Value] = struct{}{}
			}
			kept := make([]GroupMember, 0, len(g.Members))
			for _, m := range g.Members {
				if _, drop := rem[m.Value]; !drop {
					kept = append(kept, m)
				}
			}
			g.Members = kept
			return nil
		}
		list, err := decodeMemberList(val)
		if err != nil {
			return err
		}
		if verb == "replace" {
			g.Members = dedupMembers(list)
			return nil
		}
		g.Members = dedupMembers(append(g.Members, list...))
	default:
		return fmt.Errorf("%w: unsupported group patch path %q", ErrInvalidSyntax, rawPath)
	}
	return nil
}

func decodeMemberList(val any) ([]GroupMember, error) {
	items, ok := val.([]any)
	if !ok {
		if m, isMap := val.(map[string]any); isMap {
			items = []any{m}
		} else {
			return nil, fmt.Errorf("%w: members must be array or object", ErrInvalidSyntax)
		}
	}
	out := make([]GroupMember, 0, len(items))
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%w: member entry must be object", ErrInvalidSyntax)
		}
		var gm GroupMember
		for k, v := range m {
			switch strings.ToLower(k) {
			case "value":
				s, err := asString(v)
				if err != nil {
					return nil, err
				}
				gm.Value = strings.TrimSpace(s)
			case "display":
				s, err := asString(v)
				if err != nil {
					return nil, err
				}
				gm.Display = s
			case "type":
				s, err := asString(v)
				if err != nil {
					return nil, err
				}
				gm.Type = s
			}
		}
		if gm.Value == "" {
			return nil, fmt.Errorf("%w: member value is required", ErrInvalidSyntax)
		}
		out = append(out, gm)
	}
	return out, nil
}

func dedupMembers(in []GroupMember) []GroupMember {
	seen := make(map[string]struct{}, len(in))
	out := make([]GroupMember, 0, len(in))
	for _, m := range in {
		if _, dup := seen[m.Value]; dup {
			continue
		}
		seen[m.Value] = struct{}{}
		out = append(out, m)
	}
	return out
}
