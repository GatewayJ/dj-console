//go:build ignore

// Test helper for rpc_network.py. The inherited listeners belong to a private
// Docker namespace. Each forwards to the same port on the host loopback.
package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"time"
)

func forward(src *net.TCPConn, target string) {
	defer src.Close()
	dst, err := net.DialTimeout("tcp4", target, 3*time.Second)
	if err != nil {
		return // The Console may be restarting.
	}
	defer dst.Close()
	go func() {
		_, _ = io.Copy(dst, src)
		_ = dst.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(src, dst)
}

func serve(listener *net.TCPListener) {
	port := listener.Addr().(*net.TCPAddr).Port
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		client, err := listener.AcceptTCP()
		if err != nil {
			log.Fatal(err)
		}
		go forward(client, target)
	}
}

func main() {
	for _, value := range os.Args[1:] {
		fd, err := strconv.Atoi(value)
		if err != nil {
			log.Fatal(err)
		}
		file := os.NewFile(uintptr(fd), "listener")
		listener, err := net.FileListener(file)
		if err != nil {
			log.Fatal(err)
		}
		file.Close()
		go serve(listener.(*net.TCPListener))
	}
	fmt.Println("ready")
	select {}
}
