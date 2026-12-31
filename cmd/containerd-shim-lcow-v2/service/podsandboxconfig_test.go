//go:build (windows && lcow) || linux || darwin

package service

import (
	"maps"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func appendStringField(b []byte, num protowire.Number, s string) []byte {
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendString(b, s)
}

func appendMapEntry(b []byte, num protowire.Number, k, v string) []byte {
	entry := appendStringField(nil, 1, k)
	entry = appendStringField(entry, 2, v)
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, entry)
}

func TestPodSandboxConfigAnnotations(t *testing.T) {
	// hostname (2), labels (6), annotations (7), and a varint field skipped.
	var b []byte
	b = appendStringField(b, 2, "host")
	b = appendMapEntry(b, 6, "label", "not-an-annotation")
	b = appendMapEntry(b, 7, "a", "1")
	b = protowire.AppendTag(b, 99, protowire.VarintType)
	b = protowire.AppendVarint(b, 5)
	b = appendMapEntry(b, 7, "b", "")

	got, err := podSandboxConfigAnnotations(b)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a": "1", "b": ""}
	if !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	if _, err := podSandboxConfigAnnotations(b[:len(b)-1]); err == nil {
		t.Error("expected an error for a truncated message")
	}
}
