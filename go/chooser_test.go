package main

import "testing"

func TestChooseFile(t *testing.T) {
	mk := func(p string, s int64) hfFile { return hfFile{Path: p, Size: s} }
	files := []hfFile{
		mk("RVN-Q4_K_S.gguf", 15586314528), mk("RVN-Q4_K_S-multilingual.gguf", 15586314784),
		mk("RVN-Q4_K_S-mtp.gguf", 16037635296), mk("RVN-Q4_K_S-multilingual-mtp.gguf", 16037635552),
		mk("mmproj-Qwen3.8-27B-Q8_0.gguf", 629247008),
		mk("m-Q8_0-00001-of-00002.gguf", 10), mk("m-Q8_0-00002-of-00002.gguf", 20),
	}
	f, b, ok := chooseFile(files, "Q4_K_S")
	if !ok || f != "RVN-Q4_K_S.gguf" || b != 15586314528 {
		t.Fatalf("got %q %d %v", f, b, ok)
	}
	f, b, ok = chooseFile(files, "Q8_0")
	if !ok || f != "" || b != 30 {
		t.Fatalf("shards: got %q %d %v", f, b, ok)
	}
	if _, _, ok := chooseFile(files, "Q5_K_M"); ok {
		t.Fatal("no debia encontrar")
	}
}
