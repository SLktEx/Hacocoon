package controlapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"testing/synctest"

	awsplugin "github.com/SLktEx/Hacocoon/internal/adapters/aws"
	control "github.com/SLktEx/Hacocoon/internal/controller/transport"
	"github.com/SLktEx/Hacocoon/internal/core"
)

type downloadSinkFunc func([]byte) (int, error)

func (f downloadSinkFunc) Write(p []byte) (int, error) { return f(p) }

func TestDownloadCannotSucceedWithoutReceiptAndCompleteLocalWrite(t *testing.T) {
	diskErr := errors.New("destination unavailable")
	short := downloadSinkFunc(func(p []byte) (int, error) { return len(p) - 1, nil })
	broken := downloadSinkFunc(func([]byte) (int, error) { return 0, diskErr })
	for _, tc := range []struct {
		name   string
		frames []awsDownloadFrame
		sink   io.Writer
		want   error
	}{
		{"disconnected-after-data", []awsDownloadFrame{{Data: []byte("part")}}, io.Discard, control.ErrProtocol},
		{"premature-empty-frame", []awsDownloadFrame{{}}, io.Discard, control.ErrProtocol},
		{"unframed-receipt-data", []awsDownloadFrame{{Data: []byte("part"), Result: &core.CapabilityResult{}}}, io.Discard, control.ErrProtocol},
		{"oversized-data-frame", []awsDownloadFrame{{Data: make([]byte, (64<<10)+1)}}, io.Discard, control.ErrProtocol},
		{"destination-short-write", []awsDownloadFrame{{Data: []byte("part")}}, short, io.ErrShortWrite},
		{"destination-error", []awsDownloadFrame{{Data: []byte("part")}}, broken, diskErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				srv := control.NewServer()
				err := srv.RegisterStream(MethodAWSDownload, func(context.Context, json.RawMessage) (control.Stream, error) {
					return func(_ context.Context, conn net.Conn) error {
						return writeDownloadTestFrames(conn, tc.frames)
					}, nil
				})
				if err != nil {
					t.Fatal(err)
				}
				client, _, _ := setupTransportClient(t, srv, context.Background())
				result, err := client.DownloadS3(context.Background(), awsplugin.GetSpec{}, tc.sink)
				if !errors.Is(err, tc.want) || result.RequestID != "" {
					t.Fatalf("download result=%+v err=%v, want %v", result, err, tc.want)
				}
			})
		})
	}
}

func writeDownloadTestFrames(out io.Writer, frames []awsDownloadFrame) error {
	enc := json.NewEncoder(out)
	for _, frame := range frames {
		if err := enc.Encode(frame); err != nil {
			return err
		}
	}
	return nil
}

func TestDownloadWriterSplitsSingleLargeWriteWithoutChangingBytes(t *testing.T) {
	peer, conn := net.Pipe()
	defer func() { _ = peer.Close() }()
	defer func() { _ = conn.Close() }()
	var encoded bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := awsDownloadWriter{ctx, conn, json.NewEncoder(&encoded)}
	payload := append(bytes.Repeat([]byte{'a'}, 64<<10), []byte("tail")...)
	if n, err := w.Write(payload); err != nil || n != len(payload) {
		t.Fatal(n, err)
	}
	d := json.NewDecoder(&encoded)
	for _, want := range [][]byte{payload[:64<<10], payload[64<<10:]} {
		var frame awsDownloadFrame
		if err := d.Decode(&frame); err != nil || !bytes.Equal(frame.Data, want) {
			t.Fatalf("chunk length %d, error %v", len(frame.Data), err)
		}
	}
	var extra awsDownloadFrame
	if err := d.Decode(&extra); !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected extra frame: %v", err)
	}
	cancel()
	if n, err := w.Write(payload); n != 0 || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write returned %d, %v", n, err)
	}
}
