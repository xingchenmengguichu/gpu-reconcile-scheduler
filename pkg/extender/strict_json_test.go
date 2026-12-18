package extender

import (
	"errors"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

func TestDecodeExtenderBodyRejectsDuplicateJSONKeys(t *testing.T) {
	var args ExtenderArgs
	err := decodeExtenderBody(strings.NewReader(`{"Pod":{"metadata":{"name":"a"}},"Pod":{"metadata":{"name":"b"}}}`), &args)
	if !errors.Is(err, strictjson.ErrDuplicateKey) {
		t.Fatalf("decodeExtenderBody error = %v, want strictjson.ErrDuplicateKey", err)
	}
}

func TestStandardWireBodyAllowsUnknownFieldsAndRejectsDuplicateKeys(t *testing.T) {
	var args ExtenderArgs
	if err := decodeStandardExtenderBody(strings.NewReader(`{"Pod":{"metadata":{"name":"a"},"spec":{"extra":1}},"extra":"wire"}`), &args); err != nil {
		t.Fatalf("standard body with unknown fields rejected: %v", err)
	}
	if err := decodeStandardExtenderBody(strings.NewReader(`{"Pod":{},"Pod":{}}`), &args); !errors.Is(err, strictjson.ErrDuplicateKey) {
		t.Fatalf("duplicate-key standard body error = %v, want strictjson.ErrDuplicateKey", err)
	}
}

func TestNewHandlerCheckedRejectsInvalidGateWithoutPanic(t *testing.T) {
	if _, err := NewHandlerChecked(reconcile.Gate{MarginMiB: -1}, nil); err == nil {
		t.Fatal("NewHandlerChecked accepted negative margin")
	}
}
