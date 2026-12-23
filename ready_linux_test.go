package main

import (
	"bufio"
	"os"
	"testing"

	"calculator/internal/scheme"
)

func TestPipeCharacterReadiness(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	p := scheme.NewPort(bufio.NewReader(r), r)
	if p.CharReady() {
		t.Fatal("empty pipe reported ready")
	}
	data := []byte("界")
	if _, err := w.Write(data[:1]); err != nil {
		t.Fatal(err)
	}
	if p.CharReady() {
		t.Fatal("partial UTF-8 character reported ready")
	}
	if _, err := w.Write(data[1:]); err != nil {
		t.Fatal(err)
	}
	if !p.CharReady() {
		t.Fatal("complete character not reported ready")
	}
	if v, err := scheme.ReadCharacter(p.Reader(), false); err != nil || v != scheme.Character('界') {
		t.Fatalf("read %v: %v", v, err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !p.CharReady() {
		t.Fatal("EOF not ready")
	}
}
