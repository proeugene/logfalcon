//go:build js && wasm

// Command wasm exposes only fixed example IDs to the browser.
package main

import (
	"encoding/json"
	"syscall/js"

	"github.com/proeugene/logfalcon/research/demo"
)

func run(_ js.Value, args []js.Value) any {
	if len(args) != 1 || args[0].Type() != js.TypeString {
		return nil
	}
	result, err := demo.Run(args[0].String())
	if err != nil {
		return nil
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return nil
	}
	obj := js.Global().Get("JSON").Call("parse", string(encoded))
	if result.Success {
		data := js.Global().Get("Uint8Array").New(len(result.Download))
		js.CopyBytesToJS(data, result.Download)
		obj.Set("download", data)
	} else {
		obj.Set("download", js.Null())
	}
	return obj
}

func main() {
	js.Global().Call("logfalconRegister", js.FuncOf(run))
	select {}
}
