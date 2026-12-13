// imageprobe exercises the ImageMagick runtime in its Docker image.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func magick(args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "magick", args...).CombinedOutput()
	if err != nil {
		log.Fatalf("magick %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func checkImage(path, expected string, signature []byte, offset int) {
	raw, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	if len(raw) < offset+len(signature) || !bytes.Equal(raw[offset:offset+len(signature)], signature) {
		log.Fatalf("%s has an unexpected header", path)
	}
	if got := magick("identify", "+ping", "-regard-warnings", "-format", "%m %wx%h", path); got != expected {
		log.Fatalf("unexpected output format or dimensions: %s", got)
	}
	fmt.Printf("PASS: decoded %s\n", expected)
}

func checkDeadline(dir string) error {
	fifo := filepath.Join(dir, "incomplete.png")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "magick", "identify", "png:"+fifo)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return err
	}
	var writer *os.File
	for ctx.Err() == nil {
		file, err := os.OpenFile(fifo, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			writer = file
			break
		}
		if !errors.Is(err, syscall.ENXIO) {
			cancel()
			_ = cmd.Wait()
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
	if writer == nil {
		return fmt.Errorf("magick never opened the input FIFO: %v: %s", cmd.Wait(), stderr.String())
	}
	defer writer.Close()
	if _, err := writer.Write([]byte("\x89PNG\r\n\x1a\n")); err != nil {
		cancel()
		_ = cmd.Wait()
		return err
	}
	err := cmd.Wait()
	elapsed := time.Since(start)
	var exit *exec.ExitError
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) || !errors.As(err, &exit) ||
		exit.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL || elapsed > 3*time.Second {
		return fmt.Errorf("expected deadline and SIGKILL, got %v, %v after %s: %s", ctx.Err(), err, elapsed, stderr.String())
	}
	fmt.Printf("PASS: CommandContext killed and reaped blocked magick after %s (deadline 1s)\n", elapsed.Round(time.Millisecond))
	return nil
}

func main() {
	log.SetFlags(0)
	if len(os.Args) != 2 {
		log.Fatal("usage: imageprobe /path/to/sample.png")
	}
	dir, err := os.MkdirTemp("", "imageprobe-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)

	fmt.Println(strings.SplitN(magick("-version"), "\n", 2)[0])
	input := os.Args[1]
	if got := magick("identify", "-format", "%m %wx%h", input); got != "PNG 320x200" {
		log.Fatalf("unexpected fixture: %s", got)
	}
	jpeg := filepath.Join(dir, "sample.jpg")
	webp := filepath.Join(dir, "sample.webp")
	magick(input, "-auto-orient", "-resize", "256x256>", "-background", "white", "-alpha", "remove", "-alpha", "off", "-strip", "-quality", "85", jpeg)
	magick(input, "-auto-orient", "-resize", "1280x1280>", "-strip", "-quality", "80", webp)
	checkImage(jpeg, "JPEG 256x160", []byte{0xff, 0xd8, 0xff}, 0)
	checkImage(webp, "WEBP 320x200", []byte("WEBP"), 8)
	if err := checkDeadline(dir); err != nil {
		log.Fatal(err)
	}
}
