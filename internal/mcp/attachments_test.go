package mcp

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

func TestMaterializeImagesResourcesAndFullErrorText(t *testing.T) {
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(data.Bytes())
	full := strings.Repeat("full output\n", maxTruncate/10)
	result := ToolResult{IsError: true, Content: []ContentBlock{
		{Type: "text", Text: full},
		{Type: "image", MimeType: "image/png", Data: encoded},
		{Type: "resource", Resource: &ResourceContent{URI: "resource://image", MimeType: "image/png", Blob: encoded}},
		{Type: "resource", Resource: &ResourceContent{URI: "resource://notes", MimeType: "text/plain", Blob: base64.StdEncoding.EncodeToString([]byte("resource body"))}},
	}}
	out, err := result.Materialize(t.TempDir(), true)
	if err != nil || !out.IsError || len(out.Attachments) != 2 || !strings.Contains(out.Output, full) || !strings.Contains(out.Output, "resource body") {
		t.Fatalf("incomplete materialization: attachments=%d bytes=%d isErr=%v err=%v", len(out.Attachments), len(out.Output), out.IsError, err)
	}
	for _, attachment := range out.Attachments {
		got, err := os.ReadFile(attachment.Path)
		if err != nil || !bytes.Equal(got, data.Bytes()) || attachment.Mime != "image/png" {
			t.Fatalf("invalid image attachment: %+v %v", attachment, err)
		}
	}
	if strings.Contains(out.Output, encoded) {
		t.Fatal("base64 injected into text")
	}
	if len(result.Text()) > maxTruncate || len(result.FullText()) <= maxTruncate {
		t.Fatal("legacy cap and full text path are not distinct")
	}
}

func TestMaterializeRejectsBadAndOversizedBinaryWithoutLosingText(t *testing.T) {
	for _, data := range []string{"not base64!", strings.Repeat("A", base64.StdEncoding.EncodedLen(maxDecodedContent)+4)} {
		out, err := (ToolResult{Content: []ContentBlock{{Type: "text", Text: "useful payload"}, {Type: "image", MimeType: "image/png", Data: data}}}).Materialize(t.TempDir(), true)
		if err == nil || !out.IsError || len(out.Attachments) != 0 || !strings.Contains(out.Output, "useful payload") {
			t.Fatalf("invalid content accepted or text lost: %+v %v", out, err)
		}
	}
}

func TestStdioFrameMemoryLimit(t *testing.T) {
	_, err := readStdioMessage(bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", maxRPCMessageBytes+1)), 1024))
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized frame accepted: %v", err)
	}
}
