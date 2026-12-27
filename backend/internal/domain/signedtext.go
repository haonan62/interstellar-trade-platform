package domain

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// What a user signs is a short text that travels with the message:
//
//	itp/offer/v2
//	trade_id=trd_1
//	asset=ore
//	price=100
//	...
//
// The first line says what is being signed, so a signature for one purpose is
// worthless for another. Every field has its own line, always present and in this
// order, and each set of values has exactly one valid text. A signer in another
// language therefore needs no matching JSON encoder, and can show the user what
// is signed. The receiver takes the values from the text and from nowhere else.

// maxSignedText (bytes) is far above what valid terms need.
const maxSignedText = 8192

// SignedText is a text with a user's signature and the key that checks it.
type SignedText struct {
	Text      string `json:"text"`
	Signature string `json:"signature"`
	PublicKey string `json:"public_key"`
}

// SHA256 identifies the text, for a later message that agrees to it. It is empty
// for terms from before signed texts.
func (s *SignedText) SHA256() string {
	if s == nil {
		return ""
	}
	sum := sha256.Sum256([]byte(s.Text))
	return hex.EncodeToString(sum[:])
}

// Verify checks the signature.
func (s *SignedText) Verify() error {
	pub, err := base64.StdEncoding.DecodeString(s.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid public key")
	}
	sig, err := base64.StdEncoding.DecodeString(s.Signature)
	if err != nil || !ed25519.Verify(pub, []byte(s.Text), sig) {
		return errors.New("invalid signature")
	}
	return nil
}

// SignedTerms are values that a user signs.
type SignedTerms interface {
	signedAs() (purpose string, fields []signedField)
}

type signedField struct {
	name   string
	text   *string
	number *int64
}

const offerOfGoods = "itp/offer/v3"

// signedAs: an offer of goods from stock is a v3 text, which says exactly what
// is sold. Anything else is an unlisted item with a free description (v2).
func (p *OfferPayload) signedAs() (string, []signedField) {
	purpose, item := "itp/offer/v2", []signedField{{name: "asset", text: &p.Asset}}
	if g := p.Goods; g != nil {
		purpose, item = offerOfGoods, []signedField{
			{name: "asset_origin", text: &g.OriginColonyID},
			{name: "asset_code", text: &g.Code},
			{name: "asset_name", text: &g.Name},
			{name: "asset_unit", text: &g.Unit},
			{name: "quantity", number: &g.Quantity},
		}
	}
	return purpose, slices.Concat([]signedField{{name: "trade_id", text: &p.TradeID}}, item, []signedField{
		{name: "price", number: &p.Price},
		{name: "seller_user_id", text: &p.SellerUserID},
		{name: "seller_colony_id", text: &p.SellerColonyID},
		{name: "buyer_user_id", text: &p.BuyerUserID},
		{name: "buyer_username", text: &p.BuyerUsername},
		{name: "buyer_colony_id", text: &p.BuyerColonyID},
		{name: "created_at", text: &p.CreatedAt},
		{name: "expires_at", text: &p.ExpiresAt},
		{name: "settle_by", text: &p.SettleBy},
	})
}

// prepare makes room for what a text of this purpose says.
func (p *OfferPayload) prepare(purpose string) {
	p.Goods = nil
	if purpose == offerOfGoods {
		p.Goods, p.Asset = &Goods{}, ""
	}
}

func (p *AcceptancePayload) signedAs() (string, []signedField) {
	return "itp/acceptance/v2", []signedField{
		{name: "trade_id", text: &p.TradeID},
		{name: "offer_sha256", text: &p.OfferSHA256},
		{name: "price", number: &p.DebitAmount},
		{name: "seller_colony_id", text: &p.SellerColonyID},
		{name: "buyer_user_id", text: &p.BuyerUserID},
		{name: "buyer_colony_id", text: &p.BuyerColonyID},
		{name: "accepted_at", text: &p.AcceptedAt},
	}
}

func (p *CancelPayload) signedAs() (string, []signedField) {
	return "itp/cancel/v2", []signedField{
		{name: "trade_id", text: &p.TradeID},
		{name: "seller_colony_id", text: &p.SellerColonyID},
		{name: "buyer_user_id", text: &p.BuyerUserID},
		{name: "buyer_colony_id", text: &p.BuyerColonyID},
		{name: "requested_at", text: &p.RequestedAt},
	}
}

// OneLine reports whether s can be a value in a signed text.
func OneLine(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// RenderTerms returns the one valid text for these terms.
func RenderTerms(t SignedTerms) (string, error) {
	purpose, fields := t.signedAs()
	var b strings.Builder
	b.WriteString(purpose)
	for _, f := range fields {
		v := ""
		if f.number != nil {
			v = strconv.FormatInt(*f.number, 10)
		} else {
			v = *f.text
		}
		if !OneLine(v) {
			return "", BadRequest(f.name + " must not contain line breaks or control characters")
		}
		b.WriteString("\n" + f.name + "=" + v)
	}
	if b.Len() > maxSignedText {
		return "", BadRequest("the signed text is too long")
	}
	return b.String(), nil
}

// ParseTerms reads a signed text into t. It accepts only what RenderTerms writes.
func ParseTerms(text string, t SignedTerms) error {
	if p, ok := t.(interface{ prepare(purpose string) }); ok {
		first, _, _ := strings.Cut(text, "\n")
		p.prepare(first)
	}
	purpose, fields := t.signedAs()
	bad := BadRequest("the signed text is not a valid " + purpose)
	if len(text) > maxSignedText {
		return bad
	}
	lines := strings.Split(text, "\n")
	if lines[0] != purpose || len(lines) != len(fields)+1 {
		return bad
	}
	for i, f := range fields {
		v, ok := strings.CutPrefix(lines[i+1], f.name+"=")
		if !ok {
			return bad
		}
		if f.number == nil {
			*f.text = v
			continue
		}
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return bad
		}
		*f.number = n
	}
	if again, err := RenderTerms(t); err != nil || again != text { // "+1", "01", control characters
		return bad
	}
	return nil
}

// SignTerms signs terms for the user.
func (u *User) SignTerms(t SignedTerms) (*SignedText, error) {
	return signTerms(u.KeyOwner(), u.PrivateKey, u.PublicKey, t)
}

func signTerms(owner, privateKey, publicKey string, t SignedTerms) (*SignedText, error) {
	text, err := RenderTerms(t)
	if err != nil {
		return nil, err
	}
	sig, err := signBytes(owner, privateKey, []byte(text))
	if err != nil {
		return nil, InternalErr(err.Error())
	}
	return &SignedText{Text: text, Signature: sig, PublicKey: publicKey}, nil
}
