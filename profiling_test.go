package wasmtime

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGuestProfiler(t *testing.T) {
	cfg := NewConfig()
	cfg.SetEpochInterruption(true)
	engine := NewEngineWithConfig(cfg)
	store := NewStore(engine)

	wasm, err := Wat2Wasm(`(module
	  (func $inner (param i32) (result i32)
	    (local i32)
	    (loop $l
	      (local.set 1 (i32.add (local.get 1) (i32.const 1)))
	      (br_if $l (i32.lt_u (local.get 1) (local.get 0))))
	    (local.get 1))
	  (func (export "outer") (param i32) (result i32)
	    (call $inner (local.get 0))))`)
	require.NoError(t, err)
	module, err := NewModule(engine, wasm)
	require.NoError(t, err)

	profiler := NewGuestProfiler(engine, "test", time.Millisecond, []GuestProfilerModule{{Name: "m", Module: module}})

	var samples atomic.Int32
	store.SetEpochDeadline(1)
	store.SetEpochDeadlineCallback(func() (uint64, error) {
		profiler.Sample(store, time.Millisecond)
		samples.Add(1)
		return 1, nil
	})

	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				engine.IncrementEpoch()
			}
		}
	}()

	instance, err := NewInstance(store, module, nil)
	require.NoError(t, err)
	outer := instance.GetFunc(store, "outer")

	deadline := time.Now().Add(5 * time.Second)
	for samples.Load() < 5 && time.Now().Before(deadline) {
		_, err := outer.Call(store, int32(50_000_000))
		require.NoError(t, err)
	}
	close(done)
	require.GreaterOrEqual(t, samples.Load(), int32(5))

	out, err := profiler.Finish()
	require.NoError(t, err)

	var prof struct {
		Threads []struct {
			StringArray []string `json:"stringArray"`
			Samples     struct {
				Length int `json:"length"`
			} `json:"samples"`
		} `json:"threads"`
	}
	require.NoError(t, json.Unmarshal(out, &prof), string(out[:min(len(out), 400)]))
	require.NotEmpty(t, prof.Threads)
	require.GreaterOrEqual(t, prof.Threads[0].Samples.Length, 5)
	// Functions named in the name section keep their name; the others are
	// reported by index.
	require.Contains(t, prof.Threads[0].StringArray, "inner")
	require.Contains(t, prof.Threads[0].StringArray, "<wasm function 1>")

	// Finish consumed the profiler; Close is then a no-op.
	profiler.Close()
}

func TestGuestProfilerClose(t *testing.T) {
	engine := NewEngine()
	profiler := NewGuestProfiler(engine, "empty", time.Millisecond, nil)
	profiler.Close()
	profiler.Close()
}

func TestProfilingStrategyPerfMap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("perf maps are written on Unix only")
	}

	path := fmt.Sprintf("/tmp/perf-%d.map", os.Getpid())
	_ = os.Remove(path)
	t.Cleanup(func() { _ = os.Remove(path) })

	cfg := NewConfig()
	cfg.SetProfiler(ProfilingStrategyPerfMap)
	engine := NewEngineWithConfig(cfg)

	wasm, err := Wat2Wasm(`(module (func $perf_map_probe (export "f") (result i32) (i32.const 7)))`)
	require.NoError(t, err)
	module, err := NewModule(engine, wasm)
	require.NoError(t, err)
	store := NewStore(engine)
	instance, err := NewInstance(store, module, nil)
	require.NoError(t, err)
	got, err := instance.GetFunc(store, "f").Call(store)
	require.NoError(t, err)
	require.Equal(t, int32(7), got)

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(data), "perf_map_probe")
}
