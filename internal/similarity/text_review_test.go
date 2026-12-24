package similarity

import (
	"context"
	"crypto/sha1"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"

	"github.com/photoprism/photoprism/internal/config"
)

func TestTextComparison(t *testing.T) {
	doc := func(words ...string) textDocument {
		d := textDocument{}
		for i, s := range words {
			d.Lines = append(d.Lines, textLine{Text: s, Y: float64(i) / 10})
		}
		return d
	}
	for _, tc := range []struct {
		name        string
		left, right textDocument
		want        string
	}{
		{"accents", doc("AÇÃO: R$ 19,90!"), doc("acao R$19.90"), "consistent"},
		{"reflow", doc("Acesso ao", "evento"), doc("ACESSO AO EVENTO"), "consistent"},
		{"price", doc("Oferta especial para voce R$ 19,90"), doc("Oferta especial para voce R$ 19,99"), "different"},
		{"date", doc("Inscrições até 11/12"), doc("Inscrições até 12/11"), "different"},
		{"percent", doc("Desconto de 50%"), doc("Desconto de 50"), "different"},
		{"negative", doc("Saldo -300"), doc("Saldo 300"), "different"},
		{"polarity", doc("O pagamento pode ser feito por todos os associados"), doc("O pagamento não pode ser feito por todos os associados"), "different"},
		{"footer", doc(strings.Repeat("Cabeçalho ", 20), "Acesso permitido"), doc(strings.Repeat("Cabeçalho ", 20), "Acesso proibido"), "different"},
		{"one side", doc(), doc("Oferta"), "insufficient"},
		{"extra line", doc("Oferta"), doc("Oferta", "Hoje"), "different"},
		{"short words", doc("SIM"), doc("NÃO"), "different"},
		{"blank", doc(), doc(), "no_text"},
		{"weak", textDocument{Uncertain: true}, doc("Oferta"), "uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, pair := range [][2]textDocument{{tc.left, tc.right}, {tc.right, tc.left}} {
				if got := compareText(pair[0], pair[1]); got.State != tc.want {
					t.Fatalf("%+v, want %s", got, tc.want)
				}
			}
		})
	}
}

func TestTextEvidenceThreshold(t *testing.T) {
	words := textVocabulary{"sim": true, "não": true, "acesso": true, "permitido": true, "proibido": true, "total": true}
	read := func(s string, confidence int) textDocument {
		rows := "1\t1\t0\t0\t0\t0\t0\t0\t600\t100\t-1\t\n"
		for i, w := range strings.Fields(s) {
			rows += fmt.Sprintf("5\t1\t1\t1\t1\t%d\t20\t20\t50\t30\t%d\t%s\n", i+1, confidence, w)
		}
		d, err := parseTextTSV([]byte(rows), words)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	for _, s := range []string{"SIM", "xjqp LZ", "1234", "acesso xyzkq", "acesso permitido x q j"} {
		d := read(s, 99)
		if len(d.Lines) > 0 || compareText(d, read("Acesso permitido", 96)).needsReview() {
			t.Fatal(s)
		}
	}
	if d := read("Acesso permitido", 83); len(d.Lines) > 0 || compareText(d, read("Acesso proibido", 96)).needsReview() {
		t.Fatal(d)
	}
	for _, p := range [][2]string{{"Acesso permitido", "Acesso proibido"}, {"Total 19,99", "Total 19,90"}} {
		if r := compareText(read(p[0], 95), read(p[1], 95)); r.State != "different" {
			t.Fatal(r)
		}
	}
}

func TestTextOCRCache(t *testing.T) {
	if _, err := exec.LookPath("tesseract"); err != nil {
		t.Skip("requires tesseract")
	}
	t.Setenv("PHOTOPRISM_OCR_LANGUAGES", "eng")
	conf := config.NewMinimalTestConfig(t.TempDir())
	if err := os.MkdirAll(conf.OriginalsPath(), 0700); err != nil {
		t.Fatal(err)
	}
	item := Item{UID: "example", Name: "card.png", Hash: "example-hash", Kind: "photo"}
	ttf, err := opentype.Parse(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	face, err := opentype.NewFace(ttf, &opentype.FaceOptions{Size: 36, DPI: 96, Hinting: font.HintingFull})
	if err != nil {
		t.Fatal(err)
	}
	defer face.Close()
	src := image.NewRGBA(image.Rect(0, 0, 640, 140))
	draw.Draw(src, src.Bounds(), image.White, image.Point{}, draw.Src)
	pen := font.Drawer{Dst: src, Src: image.NewUniform(color.Black), Face: face, Dot: fixed.P(20, 80)}
	pen.DrawString("TOTAL PRICE 99")
	card := src
	f, err := os.Create(filepath.Join(conf.OriginalsPath(), item.Name))
	if err != nil {
		t.Fatal(err)
	}
	err = png.Encode(f, card)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(conf.OriginalsPath(), item.Name))
	if err != nil {
		t.Fatal(err)
	}
	item.Hash = fmt.Sprintf("%x", sha1.Sum(data))
	ctx := WithTextReview(context.Background(), conf)
	if _, err = recognizeText(ctx, conf, item, false); err != errTextPending {
		t.Fatal(err)
	}
	doc, err := recognizeText(ctx, conf, item, true)
	if err != nil || !strings.Contains(joinedText(doc), "99") {
		t.Fatalf("OCR returned %+v, %v", doc, err)
	}
	t.Setenv("PATH", t.TempDir())
	cached, err := recognizeText(ctx, conf, item, true)
	if err != nil || joinedText(doc) != joinedText(cached) {
		t.Fatalf("cache: %+v, %v", cached, err)
	}
	copy := item
	copy.UID = "copy"
	if r := reviewImageText(ctx, []Item{item, copy}, false); r.State != "" {
		t.Fatal(r)
	}
	copy.Hash = "other-content"
	r := ReviewResult{Revision: "base", Default: reviewStack}
	r.checkText(ctx, []Item{item, copy}, false)
	if r.Default != "review" || r.Text == nil || r.Text.State != "pending" {
		t.Fatalf("%+v", r)
	}
}
