package webmail

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const (
	// MaxAttachmentBytes bounds decoded downloads without silently truncating them.
	MaxAttachmentBytes  = 16 << 20
	maxDecodedMIMEBytes = 64 << 20
	maxMIMEParts        = 256
	maxMIMEDepth        = 16
)

var (
	// ErrAttachmentTooLarge reports an explicit decoded download size limit.
	ErrAttachmentTooLarge = errors.New("attachment exceeds download limit")
	// ErrInvalidMIME reports malformed or unsupported MIME content.
	ErrInvalidMIME = errors.New("invalid MIME message")
)

type mimeLeaf struct {
	id, filename, contentType string
	contentID, charset        string
	inline                    bool
	attachmentContentType     string
	attachment                bool
	body                      []byte
}

// visitMIME walks nested multipart structures using the same part identifiers
// for the message view, attachment download, and scheduled-draft reconstruction.
func visitMIME(raw []byte, visit func(mimeLeaf) error) error {
	return visitMIMELimited(raw, 0, visit)
}

// visitMIMELimited walks MIME with a per-leaf decoded-byte cap; 0 means the
// metadata-walk default (maxDecodedMIMEBytes).
func visitMIMELimited(raw []byte, leafLimit int64, visit func(mimeLeaf) error) error {
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("%w: headers", ErrInvalidMIME)
	}
	count := 0
	return walkMIME(textproto.MIMEHeader(msg.Header), msg.Body, "", 0, &count, leafLimit, visit)
}

func walkMIME(header textproto.MIMEHeader, body io.Reader, id string, depth int, count *int, leafLimit int64, visit func(mimeLeaf) error) error {
	*count++
	if depth > maxMIMEDepth || *count > maxMIMEParts {
		return fmt.Errorf("%w: structure limit", ErrInvalidMIME)
	}
	ct := header.Get("Content-Type")
	if ct == "" {
		ct = "text/plain"
	}
	media, params, err := mime.ParseMediaType(ct)
	if err != nil {
		return fmt.Errorf("%w: content type", ErrInvalidMIME)
	}
	decoded := body
	switch strings.ToLower(strings.TrimSpace(header.Get("Content-Transfer-Encoding"))) {
	case "base64":
		decoded = base64.NewDecoder(base64.StdEncoding, body)
	case "quoted-printable":
		decoded = quotedprintable.NewReader(body)
	case "", "7bit", "8bit", "binary":
	default:
		return fmt.Errorf("%w: transfer encoding", ErrInvalidMIME)
	}
	if strings.HasPrefix(media, "multipart/") {
		if params["boundary"] == "" {
			return fmt.Errorf("%w: boundary", ErrInvalidMIME)
		}
		reader := multipart.NewReader(decoded, params["boundary"])
		for n := 1; ; n++ {
			part, nextErr := reader.NextRawPart()
			if nextErr == io.EOF {
				return nil
			}
			if nextErr != nil {
				return fmt.Errorf("%w: multipart", ErrInvalidMIME)
			}
			partID := strconv.Itoa(n)
			if id != "" {
				partID = id + "." + partID
			}
			if err := walkMIME(part.Header, part, partID, depth+1, count, leafLimit, visit); err != nil {
				return err
			}
		}
	}
	if id == "" {
		id = "1"
	}
	filename := params["name"]
	disp, dispParams, err := mime.ParseMediaType(header.Get("Content-Disposition"))
	if err == nil && dispParams["filename"] != "" {
		filename = dispParams["filename"]
	}
	contentID := strings.Trim(header.Get("Content-ID"), "<> \t\r\n")
	// Leaf reads are bounded: metadata walks allow the full decoded bound,
	// attachment downloads pass a tighter per-part cap so an oversized part
	// fails with ErrAttachmentTooLarge without buffering past the limit.
	leafCap := int64(maxDecodedMIMEBytes)
	if leafLimit > 0 {
		leafCap = leafLimit
	}
	data, err := io.ReadAll(io.LimitReader(decoded, leafCap+1))
	if err != nil {
		return fmt.Errorf("%w: transfer data", ErrInvalidMIME)
	}
	if len(data) > int(leafCap) {
		return ErrAttachmentTooLarge
	}
	delete(params, "name")
	attachment := disp == "attachment" || filename != "" || (media != "text/plain" && media != "text/html")
	return visit(mimeLeaf{id: id, filename: filename, contentType: media, charset: params["charset"], contentID: contentID, inline: disp == "inline", attachmentContentType: mime.FormatMediaType(media, params), attachment: attachment, body: data})
}

// decodeMIMEText receives transfer-decoded bytes from one displayable leaf.
// A BOM takes precedence over MIME, followed by an HTML charset declaration.
// Plain text is never inspected for markup. Undeclared plain text uses UTF-8.
func decodeMIMEText(body []byte, label string, isHTML bool) (string, error) {
	probe := body
	if !isHTML && len(probe) > 3 {
		probe = probe[:3] // Enough for the UTF-8 and UTF-16 BOMs.
	}
	contentType := mime.FormatMediaType("text/plain", map[string]string{"charset": label})
	enc, name, certain := charset.DetermineEncoding(probe, contentType)
	// ASCII declarations are common on otherwise valid UTF-8 mail. HTML's
	// Windows-1252 fallback can also miss UTF-8 beyond its 1024-byte prescan.
	if !certain && !isHTML {
		enc, name = charset.Lookup("utf-8")
	}
	asciiLabel := strings.EqualFold(label, "us-ascii") || strings.EqualFold(label, "ascii")
	ambiguousLatin := name == "windows-1252" && (asciiLabel || (!certain && !htmlDeclaresCharset(probe)))
	if (name == "utf-8" || ambiguousLatin) && utf8.Valid(body) {
		return string(bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))), nil
	}
	r := enc.NewDecoder().Reader(bytes.NewReader(body))
	decoded, err := io.ReadAll(io.LimitReader(r, maxDecodedMIMEBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: text charset", ErrInvalidMIME)
	}
	if len(decoded) > maxDecodedMIMEBytes {
		return "", fmt.Errorf("%w: decoded text limit", ErrInvalidMIME)
	}
	return string(bytes.TrimPrefix(decoded, []byte("\xef\xbb\xbf"))), nil
}

// DetermineEncoding reports both an HTML meta declaration and its unlabelled
// Windows-1252 fallback as uncertain. Only the latter may yield to valid UTF-8.
func htmlDeclaresCharset(data []byte) bool {
	z := html.NewTokenizer(bytes.NewReader(data[:min(1024, len(data))]))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return false
		case html.StartTagToken, html.SelfClosingTagToken:
			tag, _ := z.TagName()
			if !bytes.Equal(tag, []byte("meta")) {
				continue
			}
			var pragma, hasContentCharset bool
			for {
				key, value, more := z.TagAttr()
				switch string(key) {
				case "charset":
					if e, _ := charset.Lookup(string(value)); e != nil {
						return true
					}
				case "http-equiv":
					pragma = strings.EqualFold(string(value), "content-type")
				case "content":
					_, params, _ := mime.ParseMediaType(string(value))
					e, _ := charset.Lookup(params["charset"])
					hasContentCharset = e != nil
				}
				if !more {
					break
				}
			}
			if pragma && hasContentCharset {
				return true
			}
		}
	}
}

func parseMIMEBodyStrict(raw []byte) (text, html string, atts []AttachmentMeta, err error) {
	atts = []AttachmentMeta{}
	err = visitMIME(raw, func(part mimeLeaf) error {
		var decodeErr error
		switch {
		case part.attachment:
			// Surfaced attachment list is capped (WEBMAIL-007); downloads of
			// later parts still work via their part IDs.
			if len(atts) < MaxAttachmentsPerMessage {
				atts = append(atts, AttachmentMeta{PartID: part.id, Filename: part.filename, ContentType: part.attachmentContentType, Inline: part.inline, Size: int64(len(part.body)), ContentID: part.contentID})
			}
		case part.contentType == "text/plain" && text == "":
			text, decodeErr = decodeMIMEText(part.body, part.charset, false)
		case part.contentType == "text/html" && html == "":
			html, decodeErr = decodeMIMEText(part.body, part.charset, true)
		}
		return decodeErr
	})
	return
}

func parseMIMEBody(raw []byte) (text, html string, atts []AttachmentMeta) {
	text, html, atts, _ = parseMIMEBodyStrict(raw)
	return
}

func extractMIMEPart(raw []byte, partID string) (filename, contentType string, data []byte, err error) {
	found := false
	err = visitMIMELimited(raw, MaxAttachmentBytes, func(part mimeLeaf) error {
		if part.id != partID {
			return nil
		}
		if len(part.body) > MaxAttachmentBytes {
			return ErrAttachmentTooLarge
		}
		found = true
		filename, contentType, data = part.filename, part.attachmentContentType, part.body
		if filename == "" {
			filename = "attachment-" + partID
		}
		return nil
	})
	if err != nil {
		return "", "", nil, err
	}
	if !found {
		return "", "", nil, fmt.Errorf("attachment not found")
	}
	return
}
