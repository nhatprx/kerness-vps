package main

import (
	"net"
	"net/http"
	"testing"
	"time"
)

func TestUntilIdle(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	const idle = 200 * time.Millisecond
	done := make(chan error, 1)
	begin := time.Now()
	go func() {
		done <- untilIdle(t.Context(), listener, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(3 * idle) }), idle)
	}()
	res, err := http.Get("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	select {
	case err := <-done:
		if took := time.Since(begin); err != nil || took < 4*idle {
			t.Errorf("it ended after %v: %v", took, err)
		}
	case <-time.After(10 * time.Second):
		t.Error("it never ends")
	}
}
