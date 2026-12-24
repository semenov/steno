package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"os"
	"os/exec"
	"time"
)

// Without ffmpeg, macOS's own afconvert reads files: all the usual sound, .ogg and videos too, but
// not .webm and .mkv. So nobody has to install ffmpeg for steno.

var errTooLong = errors.New("The recording is longer than 4 hours")

func decodeWithMac(ctx context.Context, path string) ([]byte, error) {
	head := make([]byte, 12)
	if f, err := os.Open(path); err != nil {
		return nil, err
	} else {
		io.ReadFull(f, head)
		f.Close()
	}
	if string(head[4:]) == "ftypqt  " { // it knows QuickTime only by its name
		if err := os.Rename(path, path+".mov"); err != nil {
			return nil, err
		}
		path += ".mov"
		defer os.Remove(path)
	}
	out := path + ".pcm"
	defer os.Remove(out)
	cmd := exec.CommandContext(ctx, "/usr/bin/afconvert", "-f", "WAVE", "-d", "LEI16@16000", "-c", "1", path, out)
	said, err := cmd.CombinedOutput()
	var pcm []byte
	if err == nil {
		pcm, err = wavData(out)
	}
	if errors.Is(err, errTooLong) {
		return nil, err
	}
	if err != nil || len(pcm) == 0 {
		log.Printf("afconvert: %v %s", err, said)
		if bytes.HasPrefix(head, []byte("\x1a\x45\xdf\xa3")) {
			return nil, errors.New("For .webm and .mkv files ffmpeg has to be installed (brew install ffmpeg)")
		}
		return nil, errors.New("This isn't audio this Mac can read")
	}
	return pcm, nil
}

// wavData finds the samples in a .wav: afconvert puts padding before them.
func wavData(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if _, err := f.Seek(12, io.SeekStart); err != nil {
		return nil, err
	}
	for {
		var h struct {
			ID   [4]byte
			Size uint32
		}
		if err := binary.Read(f, binary.LittleEndian, &h); err != nil {
			return nil, err
		}
		if string(h.ID[:]) == "data" {
			if int64(h.Size) > int64(fileMostTime/time.Second)*bytesPerSec {
				return nil, errTooLong
			}
			return io.ReadAll(io.LimitReader(f, int64(h.Size)))
		}
		if _, err := f.Seek(int64(h.Size+h.Size%2), io.SeekCurrent); err != nil {
			return nil, err
		}
	}
}
