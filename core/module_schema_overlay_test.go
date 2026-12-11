package core

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/dagger/dagger/core/workspace"
)

func TestSchemaOverlayDefaultValueDoesNotCoerce(t *testing.T) {
	for _, tc := range []struct {
		kind  TypeDefKind
		value any
		fits  bool
	}{
		{TypeDefKindInteger, json.Number("8"), true},
		{TypeDefKindInteger, "8", false},
		{TypeDefKindInteger, json.Number("1.5"), false},
		{TypeDefKindFloat, json.Number("1.5"), true},
		{TypeDefKindFloat, "1.5", false},
		{TypeDefKindBoolean, true, true},
		{TypeDefKindBoolean, "true", false},
		{TypeDefKindString, "x", true},
		{TypeDefKindString, json.Number("8"), false},
	} {
		_, err := (&Module{}).schemaOverlayDefaultValue(&TypeDef{Kind: tc.kind}, tc.value)
		require.Equal(t, tc.fits, err == nil, "%s %#v: %v", tc.kind, tc.value, err)
	}
}

func TestMayNameObject(t *testing.T) {
	require.True(t, mayNameObject(workspace.SchemaOverlayEntry{DefaultValue: "env://TOKEN"}))
	require.True(t, mayNameObject(workspace.SchemaOverlayEntry{DefaultValue: []any{"./a", "./b"}}))
	require.False(t, mayNameObject(workspace.SchemaOverlayEntry{DefaultValue: json.Number("8")}))
	require.False(t, mayNameObject(workspace.SchemaOverlayEntry{DefaultValue: []any{true}}))
}
