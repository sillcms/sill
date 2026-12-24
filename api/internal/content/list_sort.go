package content

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"gocms/api/internal/model"
)

// fieldSortPrefix starts the sort value of a custom field, as in
// fields.starts_on, so a field key never reads as a built-in sort.
const fieldSortPrefix = "fields."

// ListSortsFor returns the sort values an entry list of type typ accepts:
// ListSorts and both directions of each field the type marks sortable. A list
// of all types, where typ is empty, has ListSorts only.
func ListSortsFor(m *model.Model, typ string) []string {
	sorts := slices.Clone(ListSorts)
	t, _ := m.Type(typ)
	for _, f := range t.Fields {
		if f.Sortable {
			sorts = append(sorts, fieldSortPrefix+f.Key, "-"+fieldSortPrefix+f.Key)
		}
	}
	return sorts
}

// listOrder returns the ORDER BY clause of f.Sort and the arguments it takes,
// numbered from $first. The clause of a custom field is fixed text for its
// kind: the field comes from the model and its keys are arguments too.
func (s *Store) listOrder(f ListFilter, first int) (string, []any, error) {
	if clause, ok := listOrders[f.Sort]; ok {
		return clause, nil, nil
	}
	sorts := ListSortsFor(s.model, f.Type)
	if !slices.Contains(sorts, f.Sort) {
		return "", nil, ValidationError{Msg: "sort must be one of " + strings.Join(sorts, ", "), Field: "sort"}
	}
	key, descending := strings.CutPrefix(f.Sort, "-")
	key = strings.TrimPrefix(key, fieldSortPrefix)
	t, _ := s.model.Type(f.Type)
	field := t.Fields[slices.IndexFunc(t.Fields, func(d model.FieldDef) bool { return d.Key == key })]
	clause, args, err := fieldOrder(field, first)
	if err != nil {
		return "", nil, err
	}
	if descending {
		clause += " DESC"
	}
	return clause + " NULLS LAST, id", args, nil
}

// fieldOrder is what entries sort by for f: the value an entry shows for it,
// as model.TypeDef.Visible finds it, or NULL for none.
func fieldOrder(f model.FieldDef, first int) (string, []any, error) {
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", first+len(args)-1)
	}
	var held strings.Builder
	held.WriteString("CASE")
	for _, key := range append([]string{f.Key}, f.Was...) {
		n := arg(key)
		held.WriteString(" WHEN fields ? " + n + "::text THEN fields -> " + n + "::text")
	}
	if f.Default != nil {
		raw, err := json.Marshal(f.Default)
		if err != nil {
			return "", nil, fmt.Errorf("encode the default of field %s: %w", f.Key, err)
		}
		held.WriteString(" ELSE " + arg(string(raw)) + "::text::jsonb")
	}
	held.WriteString(" END")
	switch f.Kind {
	case model.KindSelect:
		values := make([]string, len(f.Options))
		for i, o := range f.Options {
			values[i] = o.Value
		}
		return "array_position(" + arg(values) + "::text[], (" + held.String() + ") #>> '{}')", args, nil
	case model.KindDateTime:
		// The same moment can be stored with different offsets. A value that is
		// no time, left by an older declaration, sorts as none.
		return `(SELECT CASE WHEN pg_input_is_valid(v, 'timestamptz') THEN v::timestamptz END
			FROM (SELECT (` + held.String() + `) #>> '{}' AS v) AS held)`, args, nil
	default:
		// jsonb compares numbers as numbers and texts in the database's collation.
		return "nullif(" + held.String() + ", 'null')", args, nil
	}
}
