package movie

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/tetratelabs/wazero"
)

// decryptStreamURLs decrypts the provider's protected stream_urls. The API
// returns a base64 string together with a small WebAssembly module that
// exports alloc, decrypt and memory. decrypted text is written at ptr+12 and
// decrypt returns its length.
func decryptStreamURLs(ctx context.Context, encB64 string, wasmBytes []byte) ([]string, error) {
	encB64 = strings.TrimSpace(encB64)
	enc, err := base64.StdEncoding.DecodeString(encB64)
	if err != nil {
		return nil, fmt.Errorf("decode stream_urls: %w", err)
	}
	if len(enc) == 0 {
		return nil, errors.New("stream_urls is empty")
	}
	if len(wasmBytes) == 0 {
		return nil, errors.New("stream decryptor is empty")
	}

	rt := wazero.NewRuntime(ctx)
	defer rt.Close(ctx)
	mod, err := rt.InstantiateWithConfig(ctx, wasmBytes, wazero.NewModuleConfig())
	if err != nil {
		return nil, fmt.Errorf("load stream decryptor: %w", err)
	}

	alloc := mod.ExportedFunction("alloc")
	decrypt := mod.ExportedFunction("decrypt")
	mem := mod.Memory()
	if alloc == nil || decrypt == nil || mem == nil {
		return nil, errors.New("stream decryptor is missing alloc, decrypt or memory")
	}

	res, err := alloc.Call(ctx, uint64(len(enc)))
	if err != nil || len(res) != 1 {
		return nil, fmt.Errorf("stream decryptor alloc: %v", err)
	}
	ptr := uint32(res[0])
	if !mem.Write(ptr, enc) {
		return nil, errors.New("stream decryptor memory too small")
	}

	res, err = decrypt.Call(ctx, uint64(ptr), uint64(len(enc)))
	if err != nil || len(res) != 1 {
		return nil, fmt.Errorf("stream decryptor failed: %v", err)
	}
	outLen := uint32(res[0])
	out, ok := mem.Read(ptr+12, outLen)
	if !ok {
		return nil, errors.New("stream decryptor returned an invalid range")
	}

	urls := make([]string, 0, 4)
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			urls = append(urls, line)
		}
	}
	if len(urls) == 0 {
		return nil, errors.New("stream decryptor returned no URLs")
	}
	return urls, nil
}
