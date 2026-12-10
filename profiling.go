package wasmtime

import (
	"runtime"
	"time"
)

// GuestProfilerModule names a module whose functions may appear in the
// stacks a GuestProfiler records.
type GuestProfilerModule struct {
	Name   string
	Module *Module
}

// GuestProfiler collects samples of the wasm call stack of a Store and turns
// them into a profile in the Firefox Profiler format
// (https://profiler.firefox.com).
//
// Only frames of functions in the modules given to NewGuestProfiler appear in
// the profile. A sample is taken whenever Sample is called, typically from an
// epoch deadline callback (see Store.SetEpochDeadlineCallback) driven by a
// timer that calls Engine.IncrementEpoch, and around calls into the host.
//
// A GuestProfiler is not safe for concurrent use.
type GuestProfiler struct {
	_ptr *wasmtime_guestprofiler_t
}

// NewGuestProfiler starts a profile called moduleName that expects samples
// about every interval, covering the functions of modules.
func NewGuestProfiler(engine *Engine, moduleName string, interval time.Duration, modules []GuestProfilerModule) *GuestProfiler {
	name := stringToByteVec(moduleName)
	defer wasm_byte_vec_delete(&name)

	names := make([]wasm_byte_vec_t, len(modules))
	cmods := make([]wasmtime_guestprofiler_modules_t, len(modules))

	var pinner runtime.Pinner
	defer pinner.Unpin()

	for i, m := range modules {
		names[i] = stringToByteVec(m.Name)
		pinner.Pin(&names[i])
		cmods[i] = wasmtime_guestprofiler_modules_t{name: &names[i], mod: m.Module.ptr()}
	}

	defer func() {
		for i := range names {
			wasm_byte_vec_delete(&names[i])
		}
	}()

	var modsPtr *wasmtime_guestprofiler_modules_t
	if len(cmods) > 0 {
		modsPtr = &cmods[0]
		pinner.Pin(modsPtr)
	}

	ptr := wasmtime_guestprofiler_new(engine.ptr(), &name, uint64(interval.Nanoseconds()), modsPtr, uintptr(len(cmods)))
	runtime.KeepAlive(engine)
	runtime.KeepAlive(modules)
	runtime.KeepAlive(cmods)

	p := &GuestProfiler{_ptr: ptr}
	runtime.SetFinalizer(p, func(p *GuestProfiler) { p.Close() })

	return p
}

func (p *GuestProfiler) ptr() *wasmtime_guestprofiler_t {
	ret := p._ptr
	if ret == nil {
		panic("object has been closed already")
	}
	maybeGC()
	return ret
}

// Sample records the current wasm call stack of store, or an empty stack if
// no wasm is running. delta is the CPU time spent since the previous sample;
// it is only used to weight samples and may be zero.
func (p *GuestProfiler) Sample(store *Store, delta time.Duration) {
	wasmtime_guestprofiler_sample(p.ptr(), store.ptr(), uint64(delta.Nanoseconds()))
	runtime.KeepAlive(p)
	runtime.KeepAlive(store)
}

// Finish ends the profile and returns it as JSON in the Firefox Profiler
// format. The GuestProfiler cannot be used afterwards.
func (p *GuestProfiler) Finish() ([]byte, error) {
	ptr := p.ptr()
	p._ptr = nil
	runtime.SetFinalizer(p, nil)

	out := wasm_byte_vec_t{}
	if err := wasmtime_guestprofiler_finish(ptr, &out); err != nil {
		return nil, mkError(err)
	}

	ret := goBytes(out.data, int(out.size))
	wasm_byte_vec_delete(&out)

	return ret, nil
}

// Close discards the profile without finishing it. It does nothing after
// Finish or a previous Close.
func (p *GuestProfiler) Close() {
	if p._ptr == nil {
		return
	}
	runtime.SetFinalizer(p, nil)
	wasmtime_guestprofiler_delete(p._ptr)
	p._ptr = nil
}
