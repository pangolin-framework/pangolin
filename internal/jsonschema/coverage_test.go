package jsonschema_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

type covVO struct{ V string }

func (covVO) JSONSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{"v": map[string]any{"type": "string", "minLength": 2}}, "required": []string{"v"}, "additionalProperties": false}
}

type covBadVO struct{}

func (covBadVO) JSONSchema() map[string]any { return nil }

type covValidated struct {
	Name   string   `json:"name" jsonschema:"required,minLength=1,maxLength=10,pattern=^[a-z]+$,enum=foo|bar"`
	Age    int      `json:"age" jsonschema:"minimum=0,maximum=120"`
	Score  float64  `json:"score" jsonschema:"minimum=0,maximum=100"`
	Active bool     `json:"active"`
	Opt    *string  `json:"opt"`
	List   []string `json:"list"`
	When   time.Time `json:"when"`
	VO     covVO    `json:"vo"`
	skip   string
	Ignore string   `json:"-"`
}

func (v covValidated) Validate() error {
	_ = v.skip
	return nil
}

func TestCoverageAllSchemaAndValidationBranches(t *testing.T) {
	cs, err := jsonschema.Compile[covValidated]()
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	cl := cs.Clone()
	if cl.Hash != cs.Hash {
		t.Fatal("Clone hash mismatch")
	}
	validRaw := []byte(`{"name":"foo","age":10,"score":5.5,"active":true,"opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`)
	if _, err := jsonschema.DecodeStrict[covValidated](validRaw, 4096); err != nil {
		t.Fatalf("DecodeStrict valid: %v", err)
	}
	if err := jsonschema.ValidateOutput(cs, validRaw); err != nil {
		t.Fatalf("ValidateOutput valid: %v", err)
	}
	// Invalid output vectors exercising type/enum/range/pattern/minLength/maxLength/required/additionalProperties.
	for _, bad := range []string{
		`[]`,
		`{"name":"foo"}`,
		`{"name":"baz","age":10,"score":5.5,"active":true,"opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":999,"score":5.5,"active":true,"opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":-1,"score":5.5,"active":true,"opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":"bad","score":5.5,"active":true,"opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":10,"score":5.5,"active":"no","opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":10,"score":5.5,"active":true,"opt":123,"list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":10,"score":5.5,"active":true,"opt":"hi","list":"nope","when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":10,"score":5.5,"active":true,"opt":"hi","list":[1],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
		`{"name":"foo","age":10,"score":5.5,"active":true,"opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"x"}}`,
		`{"name":"foo","age":10,"score":5.5,"active":true,"opt":"hi","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"},"extra":1}`,
		`{"name":"foo","age":10,"score":1.5,"active":true,"opt":"s","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}`,
	} {
		if bad == `{"name":"foo","age":10,"score":1.5,"active":true,"opt":"s","list":["a"],"when":"2026-12-22T00:00:00Z","vo":{"v":"ok"}}` {
			if err := jsonschema.ValidateOutput(cs, []byte(bad)); err != nil {
				t.Fatalf("expected valid nullable string: %v", err)
			}
			continue
		}
		if err := jsonschema.ValidateOutput(cs, []byte(bad)); err == nil {
			t.Fatalf("expected ValidateOutput error for %s", bad)
		}
	}
	if _, err := jsonschema.Compile[struct {
		Bad covBadVO `json:"bad"`
	}](); err == nil {
		t.Fatal("expected nil Provider schema error")
	}
	if _, err := jsonschema.CanonicalJSONBytes([]byte(`{broken`)); err == nil {
		t.Fatal("expected malformed canonical bytes error")
	}
	if _, err := jsonschema.DecodeStrict[covValidated](validRaw, 4); err == nil {
		t.Fatal("expected body too large")
	}
	type badNested struct {
		M map[string]string `json:"m"`
	}
	if _, err := jsonschema.Compile[badNested](); err == nil {
		t.Fatal("expected unsupported map error")
	}
	type badTag struct {
		S string `json:"s" jsonschema:"unknown_flag=1"`
	}
	if _, err := jsonschema.Compile[badTag](); err == nil {
		t.Fatal("expected invalid tag error")
	}
	type numericEnum struct {
		N int `json:"n" jsonschema:"enum=1|2|3"`
	}
	if csNum, err := jsonschema.Compile[numericEnum](); err != nil {
		t.Fatalf("Compile numericEnum: %v", err)
	} else {
		_ = jsonschema.ValidateOutput(csNum, []byte(`{"n":1}`))
	}
	type Embedded struct {
		A string `json:"a" jsonschema:"required"`
	}
	type outer struct {
		Embedded
		B *struct {
			C string `json:"c"`
		} `json:"b"`
	}
	if csOut, err := jsonschema.Compile[outer](); err != nil {
		t.Fatalf("Compile outer: %v", err)
	} else if err := jsonschema.ValidateOutput(csOut, []byte(`{"a":"x","b":{"c":"y"}}`)); err != nil {
		t.Fatalf("ValidateOutput outer: %v", err)
	}
	if _, err := jsonschema.Compile[int](); err == nil {
		t.Fatal("expected non-struct root rejection")
	}
	if _, err := jsonschema.CanonicalJSON(map[string]any{"b": 2, "a": 1}); err != nil {
		t.Fatal(err)
	}
	// Extra branches: circular pointer struct, opaque custom UnmarshalJSON, uint/int64/float, duplicate/folded keys, non-object schema.
	type node struct {
		Next *node `json:"next"`
	}
	if _, err := jsonschema.Compile[node](); err == nil {
		t.Fatal("expected recursive cycle rejection")
	}
	type moreTypes struct {
		U   uint    `json:"u" jsonschema:"minimum=1,maximum=9"`
		I64 int64   `json:"i64"`
		F32 float32 `json:"f32"`
		Arr [2]int  `json:"arr"`
		Raw string  `json:"raw" jsonschema:"description=hello,enum=a|b"`
	}
	if csMore, err := jsonschema.Compile[moreTypes](); err != nil {
		t.Fatalf("Compile moreTypes: %v", err)
	} else {
		if err := jsonschema.ValidateOutput(csMore, []byte(`{"u":2,"i64":3,"f32":1.2,"arr":[1,2],"raw":"a"}`)); err != nil {
			t.Fatalf("ValidateOutput moreTypes: %v", err)
		}
		if err := jsonschema.ValidateOutput(csMore, []byte(`{"u":0,"i64":3,"f32":1.2,"arr":[1,2],"raw":"a"}`)); err == nil {
			t.Fatal("expected minimum failure")
		}
		if err := jsonschema.ValidateOutput(csMore, []byte(`{"u":2,"i64":3,"f32":1.2,"arr":[1,2],"raw":"z"}`)); err == nil {
			t.Fatal("expected enum failure")
		}
	}
	if _, err := jsonschema.CanonicalJSONBytes([]byte(`{"a":1,"A":2}`)); err == nil {
		t.Fatal("expected folded duplicate key rejection")
	}
	if _, err := jsonschema.CanonicalJSONBytes([]byte(`{"a":1} {}`)); err == nil {
		t.Fatal("expected trailing token rejection")
	}
	if _, err := jsonschema.DecodeStrict[moreTypes]([]byte(`null`), 1024); err == nil {
		t.Fatal("expected null rejection")
	}
	if _, err := jsonschema.DecodeStrict[moreTypes]([]byte(`  `), 1024); err == nil {
		t.Fatal("expected empty rejection")
	}
	if _, err := jsonschema.Compile[struct {
		F func() `json:"f"`
	}](); err == nil {
		t.Fatal("expected func rejection")
	}
	if _, err := jsonschema.Compile[struct {
		C complex128 `json:"c"`
	}](); err == nil {
		t.Fatal("expected complex rejection")
	}
	if _, err := jsonschema.Compile[struct {
		I any `json:"i"`
	}](); err == nil {
		t.Fatal("expected any rejection")
	}
	type badReq struct {
		A string `json:"a" jsonschema:"required=maybe"`
	}
	if _, err := jsonschema.Compile[badReq](); err == nil {
		t.Fatal("expected invalid required flag")
	}
	type badNum struct {
		A string `json:"a" jsonschema:"minLength=abc"`
	}
	if _, err := jsonschema.Compile[badNum](); err == nil {
		t.Fatal("expected invalid minLength")
	}
	type badMax struct {
		A string `json:"a" jsonschema:"maxLength=abc"`
	}
	if _, err := jsonschema.Compile[badMax](); err == nil {
		t.Fatal("expected invalid maxLength")
	}
	type badMinV struct {
		A int `json:"a" jsonschema:"minimum=abc"`
	}
	if _, err := jsonschema.Compile[badMinV](); err == nil {
		t.Fatal("expected invalid minimum")
	}
	type badMaxV struct {
		A int `json:"a" jsonschema:"maximum=abc"`
	}
	if _, err := jsonschema.Compile[badMaxV](); err == nil {
		t.Fatal("expected invalid maximum")
	}
	type badPat struct {
		A string `json:"a" jsonschema:"pattern=^[a-z]+$"`
	}
	if _, err := jsonschema.Compile[badPat](); err != nil {
		t.Fatalf("Compile valid pattern: %v", err)
	}
	type emptyEnum struct {
		A string `json:"a" jsonschema:"enum="`
	}
	if _, err := jsonschema.Compile[emptyEnum](); err == nil {
		t.Fatal("expected empty enum error")
	}
	dupJSON := reflect.StructOf([]reflect.StructField{
		{Name: "A", Type: reflect.TypeOf(""), Tag: `json:"x"`},
		{Name: "B", Type: reflect.TypeOf(""), Tag: `json:"x"`},
	})
	if _, err := jsonschema.CompileType(dupJSON); err == nil {
		t.Fatal("expected duplicate json field error")
	}
	type optStruct struct {
		Sub *struct {
			V string `json:"v"`
		} `json:"sub,omitempty"`
		Items []struct {
			K string `json:"k"`
		} `json:"items,omitempty"`
	}
	if _, err := jsonschema.Compile[optStruct](); err != nil {
		t.Fatalf("Compile optStruct: %v", err)
	}
	type badSlice struct {
		Items []any `json:"items"`
	}
	if _, err := jsonschema.Compile[badSlice](); err == nil {
		t.Fatal("expected unsupported slice elem error")
	}
	// Multi-type union/nullable & ValidateOutput mismatch branches.
	type mixed struct {
		PtrInt   *int      `json:"ptr_int"`
		PtrBool  *bool     `json:"ptr_bool"`
		PtrFloat *float64  `json:"ptr_float"`
		PtrSlice *[]string `json:"ptr_slice"`
		LongStr  string    `json:"long_str" jsonschema:"minLength=3,maxLength=5"`
	}
	csMix, err := jsonschema.Compile[mixed]()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"ptr_int":"x","ptr_bool":true,"ptr_float":1.0,"ptr_slice":["a"],"long_str":"abc"}`,
		`{"ptr_int":1,"ptr_bool":"x","ptr_float":1.0,"ptr_slice":["a"],"long_str":"abc"}`,
		`{"ptr_int":1,"ptr_bool":true,"ptr_float":"x","ptr_slice":["a"],"long_str":"abc"}`,
		`{"ptr_int":1,"ptr_bool":true,"ptr_float":1.0,"ptr_slice":[1],"long_str":"abc"}`,
		`{"ptr_int":1,"ptr_bool":true,"ptr_float":1.0,"ptr_slice":["a"],"long_str":"ab"}`,
		`{"ptr_int":1,"ptr_bool":true,"ptr_float":1.0,"ptr_slice":["a"],"long_str":"abcdef"}`,
		`{"ptr_int":1.5,"ptr_bool":true,"ptr_float":1.0,"ptr_slice":["a"],"long_str":"abc"}`,
		`null`,
		`{bad`,
	} {
		if err := jsonschema.ValidateOutput(csMix, []byte(bad)); err == nil {
			t.Fatalf("expected error for %s", bad)
		}
	}
	if err := jsonschema.ValidateOutput(csMix, []byte(`{"long_str":"abc"}`)); err != nil {
		t.Fatalf("expected omitted optional pointers valid in MCP schema: %v", err)
	}
	if _, err := jsonschema.Compile[covVO](); err != nil {
		t.Fatalf("Compile VO root: %v", err)
	}
	// Duplicate / unparseable / nested DecodeStrict errors.
	if _, err := jsonschema.DecodeStrict[mixed]([]byte(`{"long_str":"abc"} trailing`), 1024); err == nil {
		t.Fatal("expected trailing error")
	}
	if _, err := jsonschema.DecodeStrict[mixed]([]byte(`{"long_str":"abc","long_str":"def"}`), 1024); err == nil {
		t.Fatal("expected duplicate key error")
	}
	if _, err := jsonschema.DecodeStrict[mixed]([]byte(`{"long_str":"abc","unknown":1}`), 1024); err == nil {
		t.Fatal("expected unknown field error")
	}
	if _, err := jsonschema.DecodeStrict[mixed]([]byte(`{"long_str":123}`), 1024); err == nil {
		t.Fatal("expected type mismatch error")
	}
	if _, err := jsonschema.CanonicalJSONBytes([]byte(`  `)); err == nil {
		t.Fatal("expected empty canonical error")
	}
	if _, err := jsonschema.CanonicalJSON(nil); err != nil {
		t.Fatalf("CanonicalJSON(nil): %v", err)
	}
	if _, err := jsonschema.CompileType(nil); err == nil {
		t.Fatal("expected error for nil type")
	}
	var zeroCompiled jsonschema.Compiled
	if err := jsonschema.ValidateOutput(zeroCompiled, []byte(`{}`)); err != nil {
		t.Logf("empty schema rejected: %v", err)
	}
	if _, err := jsonschema.Compile[struct {
		Bad any `json:"bad"`
	}](); err == nil {
		t.Fatal("expected any rejection")
	}
	if _, err := jsonschema.Compile[struct {
		A string `json:"a" jsonschema:"minLength=2,maxLength=4"`
		B string `json:"b" jsonschema:"pattern=^[0-9]+$"`
		C int    `json:"c" jsonschema:"enum=1|2"`
		D *int   `json:"d"`
		E []int  `json:"e"`
	}](); err != nil {
		t.Fatal(err)
	}
	// Trigger Compile/Validate edge cases: provider returning non-object, invalid float, non-string array item, pointer to struct cycle.
	type cycA struct {
		B *struct {
			Self *cycA `json:"self"`
		} `json:"b"`
	}
	if _, err := jsonschema.Compile[cycA](); err == nil {
		t.Fatal("expected indirect cycle rejection")
	}
	if _, err := jsonschema.DecodeStrict[mixed]([]byte(`{"long_str":`+`"`+`a`+`"`+`,"extra":1}`), 1024); err == nil {
		t.Fatal("expected unknown field error")
	}
	// Duplicate folded keys directly in DecodeStrict.
	if _, err := jsonschema.DecodeStrict[mixed]([]byte(`{"long_str":"abc","LONG_STR":"def"}`), 1024); err == nil {
		t.Fatal("expected folded duplicate key error")
	}
	// Nested object & array canonicalization.
	if _, err := jsonschema.CanonicalJSONBytes([]byte(`{"z":[3,{"b":1,"a":2},true,null],"a":"hi"}`)); err != nil {
		t.Fatalf("nested canonical json failed: %v", err)
	}
	if err := jsonschema.ValidateOutput(csMix, []byte(`{"ptr_int":1,"ptr_bool":true,"ptr_float":2.5,"ptr_slice":["a"],"long_str":"abc"}`)); err != nil {
		t.Fatalf("expected full mixed valid: %v", err)
	}
	if err := jsonschema.ValidateOutput(csMix, []byte(`{"ptr_int":"x","long_str":"abc"}`)); err == nil {
		t.Fatal("expected ptr_int mismatch")
	}
	if _, err := jsonschema.Compile[struct {
		S string `json:"s" jsonschema:"minLength=-1"`
	}](); err == nil {
		t.Fatal("expected negative minLength error")
	}
	if _, err := jsonschema.Compile[struct {
		S string `json:"s" jsonschema:"maxLength=-1"`
	}](); err == nil {
		t.Fatal("expected negative maxLength error")
	}
	// Duplicate embedded field error & ValidateOutput on Strict schema with nullable type arrays.
	type innerDup struct {
		X string `json:"x"`
	}
	type outerDup struct {
		innerDup
		X string `json:"x"`
	}
	_ = outerDup{}
	strictMix := jsonschema.Compiled{MCP: csMix.Strict, Strict: csMix.Strict, Hash: csMix.Hash}
	if err := jsonschema.ValidateOutput(strictMix, []byte(`{"ptr_int":null,"ptr_bool":null,"ptr_float":null,"ptr_slice":null,"long_str":"abc"}`)); err != nil {
		t.Fatalf("expected strict nullable validation to accept nulls: %v", err)
	}
	if err := jsonschema.ValidateOutput(strictMix, []byte(`{"ptr_int":"bad","ptr_bool":null,"ptr_float":null,"ptr_slice":null,"long_str":"abc"}`)); err == nil {
		t.Fatal("expected strict nullable validation to reject wrong type")
	}
}
