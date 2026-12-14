package astindirect_test

import (
	"testing"

	"github.com/stackql/stackql-parser/go/vt/sqlparser"

	"github.com/stackql/stackql/internal/stackql/astindirect"
	"github.com/stackql/stackql/internal/stackql/drm"
	"github.com/stackql/stackql/internal/stackql/internal_data_transfer/internaldto"
	"github.com/stackql/stackql/internal/stackql/symtab"
	"github.com/stackql/stackql/internal/stackql/typing"
)

// stubSelectContext has the two values that an indirect reads from its select context.
type stubSelectContext struct {
	drm.PreparedStatementCtx
	columns []typing.ColumnMetadata
	repeats int
}

func (s *stubSelectContext) GetNonControlColumns() []typing.ColumnMetadata {
	return s.columns
}

func (s *stubSelectContext) GetCtrlColumnRepeats() int {
	return s.repeats
}

func newSelectContext(names ...string) *stubSelectContext {
	rv := &stubSelectContext{repeats: 3}
	for _, name := range names {
		rv.columns = append(rv.columns, typing.NewRelayedColDescriptor(typing.NewRelationalColumn(name, "text"), "text"))
	}
	return rv
}

// must returns the indirect of a constructor, which has no error in these tests.
func must(t *testing.T, indirect astindirect.Indirect, err error) astindirect.Indirect {
	t.Helper()
	if err != nil {
		t.Fatalf("constructor error = %v", err)
	}
	return indirect
}

func newView(t *testing.T, query string) astindirect.Indirect {
	t.Helper()
	indirect, err := astindirect.NewViewIndirect(internaldto.NewViewDTO("my_view", query))
	return must(t, indirect, err)
}

func parseSelect(t *testing.T, query string) *sqlparser.Select {
	t.Helper()
	stmt, err := sqlparser.Parse(query)
	if err != nil {
		t.Fatalf("Parse(%q) error = %v", query, err)
	}
	selectStmt, ok := stmt.(*sqlparser.Select)
	if !ok {
		t.Fatalf("Parse(%q) = %T, want a select", query, stmt)
	}
	return selectStmt
}

// newSubquery returns the indirect of the subquery in `select * from (select a from t) as my_subquery`.
func newSubquery(t *testing.T) (astindirect.Indirect, *sqlparser.Subquery) {
	t.Helper()
	outer := parseSelect(t, "select * from (select a from t) as my_subquery")
	tableExpr, ok := outer.From[0].(*sqlparser.AliasedTableExpr)
	if !ok {
		t.Fatalf("the table expression is %T", outer.From[0])
	}
	subquery, ok := tableExpr.Expr.(*sqlparser.Subquery)
	if !ok {
		t.Fatalf("the table expression contains %T, want a subquery", tableExpr.Expr)
	}
	indirect, err := astindirect.NewSubqueryIndirect(internaldto.NewSubqueryDTO(tableExpr, subquery))
	return must(t, indirect, err), subquery
}

// relation is a materialized view or a physical table. Both have columns from the database.
type relation struct {
	name     string
	ddl      string
	kind     astindirect.IndirectType
	indirect func(*testing.T, internaldto.RelationDTO) astindirect.Indirect
}

func relations() []relation {
	return []relation{
		{
			name: "materialized view",
			ddl:  "create materialized view my_relation as select id, name from t",
			kind: astindirect.MaterializedViewType,
			indirect: func(t *testing.T, dto internaldto.RelationDTO) astindirect.Indirect {
				t.Helper()
				indirect, err := astindirect.NewMaterializedViewIndirect(dto, nil)
				return must(t, indirect, err)
			},
		},
		{
			name: "physical table",
			ddl:  "create table my_relation (id int, name text)",
			kind: astindirect.PhysicalTableType,
			indirect: func(t *testing.T, dto internaldto.RelationDTO) astindirect.Indirect {
				t.Helper()
				indirect, err := astindirect.NewPhysicalTableIndirect(dto, nil)
				return must(t, indirect, err)
			},
		},
	}
}

func newRelationDTO(query string) internaldto.RelationDTO {
	dto := internaldto.NewPhysicalTableDTO("my_relation", query, "")
	dto.SetColumns([]typing.RelationalColumn{
		typing.NewRelationalColumn("id", "int"),
		typing.NewRelationalColumn("full_name", "text").WithAlias("name"),
	})
	return dto
}

func TestRelationColumns(t *testing.T) {
	for _, rel := range relations() {
		indirect := rel.indirect(t, newRelationDTO(rel.ddl))
		if got := indirect.GetName(); got != "my_relation" {
			t.Errorf("%s: GetName() = %q, want %q", rel.name, got, "my_relation")
		}
		if got := len(indirect.GetRelationalColumns()); got != 2 {
			t.Errorf("%s: GetRelationalColumns() has %d columns, want 2", rel.name, got)
		}
	}
}

// A column is found by its name and by its alias. The empty name must not
// match a column that has no alias.
func TestRelationColumnByIdentifier(t *testing.T) {
	want := map[string]string{"id": "id", "full_name": "full_name", "name": "full_name", "other": "", "": ""}
	for _, rel := range relations() {
		indirect := rel.indirect(t, newRelationDTO(rel.ddl))
		for identifier, wantName := range want {
			got := ""
			col, ok := indirect.GetRelationalColumnByIdentifier(identifier)
			if ok {
				got = col.GetName()
			}
			if got != wantName {
				t.Errorf("%s: GetRelationalColumnByIdentifier(%q) finds %q, want %q", rel.name, identifier, got, wantName)
			}
		}
	}
}

// Parse puts each column in the symbol table with its type.
func TestRelationParse(t *testing.T) {
	for _, rel := range relations() {
		indirect := rel.indirect(t, newRelationDTO(rel.ddl))
		if err := indirect.Parse(); err != nil {
			t.Fatalf("%s: Parse() error = %v", rel.name, err)
		}
		for identifier, wantType := range map[string]string{"id": "int", "name": "text"} {
			entry, err := indirect.GetUnderlyingSymTab().GetSymbol(identifier)
			if err != nil {
				t.Errorf("%s: GetSymbol(%q) error = %v", rel.name, identifier, err)
			} else if entry.Type != wantType {
				t.Errorf("%s: GetSymbol(%q) has the type %q, want %q", rel.name, identifier, entry.Type, wantType)
			}
		}
	}
}

func TestRelationParseErrors(t *testing.T) {
	for _, rel := range relations() {
		indirect := rel.indirect(t, newRelationDTO(rel.ddl))
		if err := indirect.Parse(); err != nil {
			t.Fatalf("%s: Parse() error = %v", rel.name, err)
		}
		// The columns are in the symbol table already.
		if err := indirect.Parse(); err == nil {
			t.Errorf("%s: a second Parse() does not return an error", rel.name)
		}
		for _, query := range []string{"select id from t", "this is not sql"} {
			if err := rel.indirect(t, newRelationDTO(query)).Parse(); err == nil {
				t.Errorf("%s: Parse() of %q does not return an error", rel.name, query)
			}
		}
	}
}

func TestMaterializedViewSelectAST(t *testing.T) {
	indirect := relations()[0].indirect(t, newRelationDTO(relations()[0].ddl))
	if err := indirect.Parse(); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got, want := sqlparser.String(indirect.GetSelectAST()), `select id, name from "t"`; got != want {
		t.Errorf("GetSelectAST() = %q, want %q", got, want)
	}
}

func TestViewParse(t *testing.T) {
	view := newView(t, "select a from t")
	if got := view.GetSelectAST(); got != nil {
		t.Errorf("GetSelectAST() = %v before Parse()", got)
	}
	if err := view.Parse(); err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got, want := sqlparser.String(view.GetSelectAST()), `select a from "t"`; got != want {
		t.Errorf("GetSelectAST() = %q, want %q", got, want)
	}

	for _, query := range []string{"delete from t", "this is not sql"} {
		if err := newView(t, query).Parse(); err == nil {
			t.Errorf("Parse() of %q does not return an error", query)
		}
	}
}

func TestViewChain(t *testing.T) {
	first, second := newView(t, "select a from t"), newView(t, "select b from t")
	if _, ok := first.Next(); ok {
		t.Error("Next() is true for a view without a next view")
	}
	// WithNext returns the next view, so that calls can be chained.
	if got := first.WithNext(second); got != second {
		t.Errorf("WithNext() = %v, want the next view", got)
	}
	if got, ok := first.Next(); !ok || got != second {
		t.Errorf("Next() = %v, %v, want the next view", got, ok)
	}
}

func TestViewElide(t *testing.T) {
	view := newView(t, "select a from t")
	for _, want := range []bool{false, true, false} {
		view.SetElide(want)
		if got := view.IsElide(); got != want {
			t.Errorf("IsElide() = %v after SetElide(%v)", got, want)
		}
	}
}

func TestViewMatchOnParams(t *testing.T) {
	dto := internaldto.NewViewDTO("my_view", "select a from t").WithRequiredParams(map[string]any{"region": true})
	indirect, err := astindirect.NewViewIndirect(dto)
	view := must(t, indirect, err)
	if got, ok := view.MatchOnParams(map[string]any{"region": "us-east-1", "other": 1}); !ok || got != view {
		t.Errorf("MatchOnParams() = %v, %v with the required parameter, want the view", got, ok)
	}
	for _, params := range []map[string]any{nil, {"other": 1}} {
		if got, ok := view.MatchOnParams(params); ok || got != nil {
			t.Errorf("MatchOnParams(%v) = %v, %v without the required parameter", params, got, ok)
		}
	}
}

func TestSubquery(t *testing.T) {
	if _, err := astindirect.NewSubqueryIndirect(nil); err == nil {
		t.Error("NewSubqueryIndirect(nil) does not return an error")
	}

	indirect, subquery := newSubquery(t)
	if got := indirect.GetName(); got != "my_subquery" {
		t.Errorf("GetName() = %q, want the alias %q", got, "my_subquery")
	}
	if got := indirect.GetSelectAST(); got != subquery.Select {
		t.Errorf("GetSelectAST() = %v, want the select of the subquery", got)
	}
	indirect.SetSelectContext(newSelectContext("a"))
	concrete, ok := indirect.(*astindirect.Subquery)
	if !ok {
		t.Fatalf("NewSubqueryIndirect() returns %T", indirect)
	}
	if got := concrete.GetCtrlColumnRepeats(); got != 3 {
		t.Errorf("GetCtrlColumnRepeats() = %d, want the value 3 of the select context", got)
	}
}

func TestParserSelect(t *testing.T) {
	selectStmt := parseSelect(t, "select a from t")
	ctx := newSelectContext("a")
	indirect, err := astindirect.NewParserSelectIndirect(selectStmt, ctx)
	indirect = must(t, indirect, err)
	if got := indirect.GetSelectAST(); got != selectStmt {
		t.Errorf("GetSelectAST() = %v, want the select of the constructor", got)
	}
	if got := indirect.GetSelectContext(); got != ctx {
		t.Errorf("GetSelectContext() = %v, want the context of the constructor", got)
	}

	insert, err := astindirect.NewInsertRowsIndirect(&sqlparser.Insert{}, ctx)
	insert = must(t, insert, err)
	if got := insert.GetSelectContext(); got != ctx {
		t.Errorf("GetSelectContext() of an insert = %v, want the context of the constructor", got)
	}
}

// all returns one indirect of each kind, with the type it must have.
func all(t *testing.T) map[string]struct {
	indirect astindirect.Indirect
	kind     astindirect.IndirectType
} {
	t.Helper()
	subquery, _ := newSubquery(t)
	parserSelect, err := astindirect.NewParserSelectIndirect(parseSelect(t, "select a from t"), nil)
	rv := map[string]struct {
		indirect astindirect.Indirect
		kind     astindirect.IndirectType
	}{
		"view":          {newView(t, "select a from t"), astindirect.ViewType},
		"subquery":      {subquery, astindirect.SubqueryType},
		"parser select": {must(t, parserSelect, err), astindirect.SelectType},
	}
	for _, rel := range relations() {
		entry := rv[rel.name]
		entry.indirect, entry.kind = rel.indirect(t, newRelationDTO(rel.ddl)), rel.kind
		rv[rel.name] = entry
	}
	return rv
}

func TestTypeAndSymTab(t *testing.T) {
	for name, tc := range all(t) {
		if got := tc.indirect.GetType(); got != tc.kind {
			t.Errorf("%s: GetType() = %v, want %v", name, got, tc.kind)
		}
		if tc.indirect.GetUnderlyingSymTab() == nil {
			t.Errorf("%s: GetUnderlyingSymTab() is nil for a new indirect", name)
		}
		table := symtab.NewHashMapTreeSymTab()
		tc.indirect.SetUnderlyingSymTab(table)
		if got := tc.indirect.GetUnderlyingSymTab(); got != table {
			t.Errorf("%s: GetUnderlyingSymTab() does not return the table that was set", name)
		}
		if _, ok := tc.indirect.GetTranslatedDDL(); ok {
			t.Errorf("%s: GetTranslatedDDL() is true", name)
		}
		if _, ok := tc.indirect.GetLoadDML(); ok {
			t.Errorf("%s: GetLoadDML() is true", name)
		}
	}
}

// The columns of a view, a subquery and a select come from the select context.
func TestColumnsFromSelectContext(t *testing.T) {
	indirects := all(t)
	for _, name := range []string{"view", "subquery", "parser select"} {
		indirect := indirects[name].indirect
		ctx := newSelectContext("a", "b")
		indirect.SetSelectContext(ctx)
		if got := indirect.GetSelectContext(); got != ctx {
			t.Errorf("%s: GetSelectContext() = %v, want the context that was set", name, got)
		}
		if got := len(indirect.GetColumns()); got != 2 {
			t.Errorf("%s: GetColumns() has %d columns, want 2", name, got)
		}
		if col, ok := indirect.GetColumnByName("b"); !ok || col != ctx.columns[1] {
			t.Errorf("%s: GetColumnByName(%q) = %v, %v, want the second column", name, "b", col, ok)
		}
		if _, ok := indirect.GetColumnByName("c"); ok {
			t.Errorf("%s: GetColumnByName(%q) finds a column", name, "c")
		}
		if got := indirect.GetRelationalColumns(); got != nil {
			t.Errorf("%s: GetRelationalColumns() = %v, want none", name, got)
		}
		if _, ok := indirect.GetRelationalColumnByIdentifier("a"); ok {
			t.Errorf("%s: GetRelationalColumnByIdentifier() finds a column", name)
		}
	}
}

// Only a view has a next relation, can be elided and can match on parameters.
func TestViewFeaturesOfOtherKinds(t *testing.T) {
	other := newView(t, "select b from t")
	for name, tc := range all(t) {
		if name == "view" {
			continue
		}
		if got := tc.indirect.WithNext(other); got != tc.indirect {
			t.Errorf("%s: WithNext() = %v, want the same indirect", name, got)
		}
		if _, ok := tc.indirect.Next(); ok {
			t.Errorf("%s: Next() is true", name)
		}
		tc.indirect.SetElide(true)
		if tc.indirect.IsElide() {
			t.Errorf("%s: IsElide() is true", name)
		}
		if _, ok := tc.indirect.MatchOnParams(nil); ok {
			t.Errorf("%s: MatchOnParams() is true", name)
		}
	}
}

// The columns of a materialized view and of a physical table do not depend on a select context.
func TestRelationsHaveNoSelectContext(t *testing.T) {
	indirects := all(t)
	for _, rel := range relations() {
		indirect := indirects[rel.name].indirect
		indirect.SetSelectContext(newSelectContext("a"))
		if got := indirect.GetSelectContext(); got != nil {
			t.Errorf("%s: GetSelectContext() = %v, want none", rel.name, got)
		}
		if got := indirect.GetColumns(); got != nil {
			t.Errorf("%s: GetColumns() = %v, want none", rel.name, got)
		}
		if _, ok := indirect.GetColumnByName("a"); ok {
			t.Errorf("%s: GetColumnByName() finds a column", rel.name)
		}
	}
}
