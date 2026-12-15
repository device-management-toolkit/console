package v1

import (
	"errors"
	"fmt"
	"strings"

	"github.com/device-management-toolkit/console/internal/entity"
)

// queryTrue is a true boolean query value.
const queryTrue = "true"

// maxFilterLength caps $filter so one request can't build an oversized query.
const maxFilterLength = 1024

// ErrInvalidFilter is returned for a $filter the device list does not support.
var ErrInvalidFilter = errors.New("parameter supports skuType eq vPro|ISM|none, currentMode eq ACM|CCM|notActivated, " +
	"lmsInstalled eq true|false, contains(os,'text') and startswith(amtVersion,'text'), joined with and/or and parentheses")

// parseDeviceFilter parses the device list's OData $filter. An empty value means no filter.
//
//	expr    = and *("or" and)
//	and     = primary *("and" primary)
//	primary = "(" expr ")" / field "eq" value / ("contains" / "startswith") "(" field "," string ")"
func parseDeviceFilter(value string) (*entity.DeviceFilter, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil //nolint:nilnil // no filter is not an error
	}

	if len(value) > maxFilterLength {
		return nil, invalidFilter("longer than %d characters", maxFilterLength)
	}

	tokens, err := tokenizeFilter(value)
	if err != nil {
		return nil, err
	}

	p := filterParser{tokens: tokens}

	f, err := p.expr()
	if err != nil {
		return nil, err
	}

	if p.pos < len(p.tokens) {
		return nil, invalidFilter("unexpected %q", p.tokens[p.pos].text)
	}

	return &f, nil
}

func invalidFilter(format string, args ...any) error {
	return fmt.Errorf("invalid $filter parameter (%s): %w", fmt.Sprintf(format, args...), ErrInvalidFilter)
}

type filterToken struct {
	text   string
	quoted bool // a 'string' literal; text is its unquoted value
}

// tokenizeFilter splits $filter into words, 'strings' and ( ) , marks.
func tokenizeFilter(s string) ([]filterToken, error) {
	var tokens []filterToken

	for i := 0; i < len(s); {
		switch s[i] {
		case ' ', '\t':
			i++
		case '(', ')', ',':
			tokens = append(tokens, filterToken{text: s[i : i+1]})
			i++
		case '\'':
			text, end, err := readFilterString(s, i)
			if err != nil {
				return nil, err
			}

			tokens = append(tokens, filterToken{text: text, quoted: true})
			i = end
		default:
			start := i
			for i < len(s) && !strings.ContainsRune(" \t(),'", rune(s[i])) {
				i++
			}

			tokens = append(tokens, filterToken{text: s[start:i]})
		}
	}

	return tokens, nil
}

// readFilterString reads the 'string' starting at s[start] (” is a quote inside
// one) and returns its value and the index just past it.
func readFilterString(s string, start int) (value string, end int, err error) {
	var b strings.Builder

	for i := start + 1; i < len(s); i++ {
		if s[i] != '\'' {
			b.WriteByte(s[i])

			continue
		}

		if i+1 < len(s) && s[i+1] == '\'' {
			b.WriteByte('\'')

			i++

			continue
		}

		return b.String(), i + 1, nil
	}

	return "", 0, invalidFilter("unterminated string")
}

type filterParser struct {
	tokens []filterToken
	pos    int
}

// next returns the next token and moves past it; ok is false at the end.
func (p *filterParser) next() (filterToken, bool) {
	if p.pos >= len(p.tokens) {
		return filterToken{}, false
	}

	p.pos++

	return p.tokens[p.pos-1], true
}

// keyword moves past the next token if it is the unquoted word w (any case).
func (p *filterParser) keyword(w string) bool {
	if p.pos < len(p.tokens) && !p.tokens[p.pos].quoted && strings.EqualFold(p.tokens[p.pos].text, w) {
		p.pos++

		return true
	}

	return false
}

func (p *filterParser) expect(w string) error {
	if !p.keyword(w) {
		return invalidFilter("expected %q", w)
	}

	return nil
}

func (p *filterParser) expr() (entity.DeviceFilter, error) {
	return p.joined("or", entity.DeviceFilterOpOr, p.and)
}

func (p *filterParser) and() (entity.DeviceFilter, error) {
	return p.joined("and", entity.DeviceFilterOpAnd, p.primary)
}

// joined parses operand *(word operand), returning the single operand when there is no word.
func (p *filterParser) joined(word string, op entity.DeviceFilterOp, operand func() (entity.DeviceFilter, error)) (entity.DeviceFilter, error) {
	first, err := operand()
	if err != nil {
		return entity.DeviceFilter{}, err
	}

	operands := []entity.DeviceFilter{first}

	for p.keyword(word) {
		next, err := operand()
		if err != nil {
			return entity.DeviceFilter{}, err
		}

		operands = append(operands, next)
	}

	if len(operands) == 1 {
		return first, nil
	}

	return entity.DeviceFilter{Op: op, Operands: operands}, nil
}

func (p *filterParser) primary() (entity.DeviceFilter, error) {
	if p.keyword("(") {
		f, err := p.expr()
		if err != nil {
			return entity.DeviceFilter{}, err
		}

		return f, p.expect(")")
	}

	if p.keyword("contains") {
		return p.function("os", entity.FilterOSContains)
	}

	if p.keyword("startswith") {
		return p.function("amtVersion", entity.FilterAMTVersionPrefix)
	}

	field, ok := p.next()
	if !ok || field.quoted {
		return entity.DeviceFilter{}, invalidFilter("expected a field")
	}

	if err := p.expect("eq"); err != nil {
		return entity.DeviceFilter{}, err
	}

	value, ok := p.next()
	if !ok {
		return entity.DeviceFilter{}, invalidFilter("expected a value")
	}

	term, err := equalityTerm(field.text, value.text)
	if err != nil {
		return entity.DeviceFilter{}, err
	}

	return entity.DeviceFilter{Term: term}, nil
}

// function parses "(field,'text')" after contains or startswith; field is the only one allowed.
func (p *filterParser) function(field string, kind entity.DeviceFilterField) (entity.DeviceFilter, error) {
	if err := p.expect("("); err != nil {
		return entity.DeviceFilter{}, err
	}

	if err := p.expect(field); err != nil {
		return entity.DeviceFilter{}, err
	}

	if err := p.expect(","); err != nil {
		return entity.DeviceFilter{}, err
	}

	text, ok := p.next()
	if !ok || !text.quoted {
		return entity.DeviceFilter{}, invalidFilter("expected a 'string'")
	}

	if err := p.expect(")"); err != nil {
		return entity.DeviceFilter{}, err
	}

	return entity.DeviceFilter{Term: entity.DeviceFilterTerm{Field: kind, Text: strings.ToLower(text.text)}}, nil
}

var (
	skuTypes = map[string]entity.SKUType{
		"vpro": entity.SKUTypeVPro, "ism": entity.SKUTypeISM, "none": entity.SKUTypeNone,
	}
	controlModes = map[string]entity.ControlMode{
		"acm": entity.ControlModeACM, "ccm": entity.ControlModeCCM, "notactivated": entity.ControlModeNotActivated,
	}
	lmsInstalled = map[string]bool{queryTrue: true, "false": false}
)

// equalityTerm builds field eq value. Field names and values are matched in any case.
func equalityTerm(field, value string) (entity.DeviceFilterTerm, error) {
	value = strings.ToLower(value)

	switch strings.ToLower(field) {
	case "skutype":
		if t, ok := skuTypes[value]; ok {
			return entity.DeviceFilterTerm{Field: entity.FilterSKUType, SKUType: t}, nil
		}
	case "currentmode":
		if m, ok := controlModes[value]; ok {
			return entity.DeviceFilterTerm{Field: entity.FilterControlMode, ControlMode: m}, nil
		}
	case "lmsinstalled":
		if b, ok := lmsInstalled[value]; ok {
			return entity.DeviceFilterTerm{Field: entity.FilterLMSInstalled, LMSInstalled: b}, nil
		}
	default:
		return entity.DeviceFilterTerm{}, invalidFilter("unknown field %q", field)
	}

	return entity.DeviceFilterTerm{}, invalidFilter("unsupported value %q for %s", value, field)
}
