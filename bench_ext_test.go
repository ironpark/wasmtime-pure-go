package wasmtime

import (
	"testing"
)

// hostCallBench sets up a module whose `loop` export calls the unchecked host
// function `host.inc` n times, and whose `nop` export does nothing.
func hostCallBench(tb testing.TB) (*Store, *Func, *Func) {
	tb.Helper()

	engine := NewEngine()
	store := NewStore(engine)
	linker := NewLinker(engine)
	i32 := NewValType(KindI32)

	err := linker.FuncNewUnchecked("host", "inc", NewFuncType([]*ValType{i32}, []*ValType{i32}),
		func(_ *Caller, vals []ValRaw) *Trap {
			vals[0] = ValRawI32(vals[0].I32() + 1)
			return nil
		})
	if err != nil {
		tb.Fatal(err)
	}

	wasm, err := Wat2Wasm(`(module
	  (import "host" "inc" (func $inc (param i32) (result i32)))
	  (func (export "loop") (param $n i32) (result i32)
	    (local $acc i32)
	    (block $done
	      (loop $next
	        (br_if $done (i32.eqz (local.get $n)))
	        (local.set $acc (call $inc (local.get $acc)))
	        (local.set $n (i32.sub (local.get $n) (i32.const 1)))
	        (br $next)))
	    (local.get $acc))
	  (func (export "nop") (param i32) (result i32) (local.get 0)))`)
	if err != nil {
		tb.Fatal(err)
	}

	module, err := NewModule(engine, wasm)
	if err != nil {
		tb.Fatal(err)
	}

	instance, err := linker.Instantiate(store, module)
	if err != nil {
		tb.Fatal(err)
	}

	return store, instance.GetFunc(store, "loop"), instance.GetFunc(store, "nop")
}

const hostCallsPerOp = 1000

// BenchmarkHostCall measures calls from wasm into an unchecked Go function;
// one operation is 1000 calls.
func BenchmarkHostCall(b *testing.B) {
	store, loop, _ := hostCallBench(b)
	vals := []ValRaw{ValRawI32(hostCallsPerOp)}

	for b.Loop() {
		vals[0] = ValRawI32(hostCallsPerOp)
		if err := loop.CallUnchecked(store, vals); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkHostCallParallel is BenchmarkHostCall with a store per goroutine.
func BenchmarkHostCallParallel(b *testing.B) {
	b.RunParallel(func(pb *testing.PB) {
		store, loop, _ := hostCallBench(b)
		vals := []ValRaw{{}}

		for pb.Next() {
			vals[0] = ValRawI32(hostCallsPerOp)
			if err := loop.CallUnchecked(store, vals); err != nil {
				b.Error(err)

				return
			}
		}
	})
}

// BenchmarkCallUnchecked measures calls from Go into a wasm function that
// returns its argument.
func BenchmarkCallUnchecked(b *testing.B) {
	store, _, nop := hostCallBench(b)
	vals := []ValRaw{{}}

	for b.Loop() {
		vals[0] = ValRawI32(1)
		if err := nop.CallUnchecked(store, vals); err != nil {
			b.Fatal(err)
		}
	}
}
