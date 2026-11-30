package email

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

// strictWalk parses raw as a MIME tree with the stdlib parsers and returns
// the tree as "type(child,child)". It fails on a header block that ends
// before Content-Type, a multipart without a boundary, or any leaf whose
// body still carries a boundary delimiter / MIME header lines.
func strictWalk(t *testing.T, hdr map[string][]string, body io.Reader) string {
	t.Helper()
	ct := ""
	if v := hdr["Content-Type"]; len(v) > 0 {
		ct = v[0]
	}
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil {
		t.Fatalf("Content-Type %q: %v", ct, err)
	}
	if !strings.HasPrefix(mt, "multipart/") {
		b, _ := io.ReadAll(body)
		if bytes.Contains(b, []byte("\r\n--")) && bytes.Contains(b, []byte("Content-Type:")) {
			t.Fatalf("leaf %s carries MIME structure as text: %q", mt, b)
		}
		return mt
	}
	mr := multipart.NewReader(body, params["boundary"])
	var kids []string
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("%s: next part: %v", mt, err)
		}
		kids = append(kids, strictWalk(t, p.Header, p))
	}
	if len(kids) == 0 {
		t.Fatalf("%s has no parts", mt)
	}
	return mt + "(" + strings.Join(kids, ",") + ")"
}

// TestBuildEmail_NestedMultipartParsesStrictly builds each body layout the
// composer emits and walks the result with stdlib parsers (re #578): every
// nested multipart must carry its boundary, so no inner delimiter or part
// header is left as body text for the recipient.
func TestBuildEmail_NestedMultipartParsesStrictly(t *testing.T) {
	blobs := memBlobs{data: map[string][]byte{"att1": []byte("hello attachment"), "img": []byte("png")}}
	longName := strings.Repeat("Bericht Übersicht ", 12) + ".pdf"
	subj := "Re: Terminvorschlag für eine Veranstaltung im Herbst 2027 mit einem sehr langen Betreff"
	want := map[string]string{
		"alt+att":        "multipart/mixed(multipart/alternative(text/plain,text/html),application/pdf)",
		"alt+inline+att": "multipart/mixed(multipart/related(multipart/alternative(text/plain,text/html),image/png),application/pdf)",
		"alt+inline":     "multipart/related(multipart/alternative(text/plain,text/html),image/png)",
		"alt":            "multipart/alternative(text/plain,text/html)",
	}
	for name, in := range map[string]emailCreateInput{
		"alt+att": {
			BodyValues:      map[string]emailBodyValue{"1": {Value: "plain\nbody"}, "2": {Value: "<p>html</p>"}},
			attachmentParts: []emailBodyStructurePart{{Type: "application/pdf", BlobID: "att1", Name: longName, Disposition: "attachment"}},
		},
		"alt+inline+att": {
			BodyValues:      map[string]emailBodyValue{"1": {Value: "plain\nbody"}, "2": {Value: "<p>html</p>"}},
			inlineParts:     []emailBodyStructurePart{{Type: "image/png", BlobID: "img", Name: "a.png", Disposition: "inline", Cid: "c1"}},
			attachmentParts: []emailBodyStructurePart{{Type: "application/pdf", BlobID: "att1", Name: "a.pdf", Disposition: "attachment"}},
		},
		"alt+inline": {
			BodyValues:  map[string]emailBodyValue{"1": {Value: "plain\nbody"}, "2": {Value: "<p>html</p>"}},
			inlineParts: []emailBodyStructurePart{{Type: "image/png", BlobID: "img", Name: "a.png", Disposition: "inline", Cid: "c1"}},
		},
		"alt": {
			BodyValues: map[string]emailBodyValue{"1": {Value: "plain\nbody"}, "2": {Value: "<p>html</p>"}},
		},
	} {
		in.From = []emailAddress{{Name: "Hans Hübner (Vorstandsvorsitzender VzEkC e.V.)", Email: "vorsitz@classic-computing.de"}}
		in.To = []emailAddress{{Name: "FEZ Vermietung", Email: "vermietung@fez-berlin.de"}}
		in.Cc = []emailAddress{{Name: "Melina Ellerbrock", Email: "m.ellerbrock@fez-berlin.de"}, {Name: "Ronald Matz", Email: "r.matz@fez-berlin.de"}}
		in.Subject = &subj
		in.InReplyTo = []string{"<GV0P278MB0123.DEUP278.PROD.OUTLOOK.COM>"}
		in.References = []string{"<a@b>", "<GV0P278MB0123456789012345678901234567890123456789.DEUP278.PROD.OUTLOOK.COM>", "<c@d>"}
		in.TextBody = []emailBodyPart{{PartID: "1", Type: "text/plain"}}
		in.HtmlBody = []emailBodyPart{{PartID: "2", Type: "text/html"}}
		raw, err := buildEmailFromProperties(context.Background(), nil, blobs, in, time.Unix(1794121361, 0), "h")
		if err != nil {
			t.Fatal(err)
		}
		msg, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tree := strictWalk(t, msg.Header, msg.Body)
		if tree != want[name] {
			t.Errorf("%s: tree %s, want %s", name, tree, want[name])
		}
	}
}
