package v1

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/device-management-toolkit/console/internal/entity"
)

var deviceFilterToken = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9]*|[(),]|'(?:[^']|'')*')`)

type deviceQueryError string

func (err deviceQueryError) Error() string { return string(err) }

const (
	maxDeviceFilterBytes = 8192
	maxDeviceFilterDepth = 64
)

type deviceFilterParser struct {
	rest   string
	token  string
	spaced bool
}

func (parser *deviceFilterParser) next() {
	trimmed := strings.TrimLeftFunc(parser.rest, unicode.IsSpace)
	parser.spaced = len(trimmed) < len(parser.rest)
	parser.rest = trimmed
	parser.token = deviceFilterToken.FindString(parser.rest)
	parser.rest = parser.rest[len(parser.token):]
}

func (parser *deviceFilterParser) take(token string) bool {
	if parser.token != token {
		return false
	}

	parser.next()

	return true
}

func parseDeviceFilter(value string) (*entity.DeviceFilter, error) {
	if len(value) > maxDeviceFilterBytes {
		return nil, deviceQueryError("filter exceeds 8192 bytes")
	}

	parser := deviceFilterParser{rest: value}
	parser.next()

	filter, err := parser.expression(0, "or")
	if err != nil {
		return nil, err
	}

	if parser.token != "" || parser.rest != "" {
		return nil, deviceQueryError("unexpected input after expression")
	}

	return filter, nil
}

func (parser *deviceFilterParser) expression(depth int, operator string) (*entity.DeviceFilter, error) {
	read := func() (*entity.DeviceFilter, error) { return parser.predicate(depth) }
	if operator == "or" {
		read = func() (*entity.DeviceFilter, error) { return parser.expression(depth, "and") }
	}

	first, err := read()
	if err != nil || parser.token != operator {
		return first, err
	}

	filters := []*entity.DeviceFilter{first}

	for parser.token == operator {
		if !parser.spaced {
			return nil, deviceQueryError(fmt.Sprintf("expected whitespace before %s", operator))
		}

		parser.next()

		if !parser.spaced {
			return nil, deviceQueryError(fmt.Sprintf("expected whitespace after %s", operator))
		}

		filter, err := read()
		if err != nil {
			return nil, err
		}

		filters = append(filters, filter)
	}

	return &entity.DeviceFilter{Operator: operator, Children: filters}, nil
}

func (parser *deviceFilterParser) predicate(depth int) (*entity.DeviceFilter, error) {
	if parser.take("(") {
		if depth >= maxDeviceFilterDepth {
			return nil, deviceQueryError("parentheses nested too deeply")
		}

		filter, err := parser.expression(depth+1, "or")
		if err != nil {
			return nil, err
		}

		if !parser.take(")") {
			return nil, deviceQueryError("expected closing parenthesis")
		}

		return filter, nil
	}

	field := parser.token
	parser.next()

	switch field {
	case entity.DeviceSKU, entity.DeviceMode, entity.DeviceLMS:
		return parser.equality(field)
	case "contains":
		return parser.textFunction(field, entity.DeviceOS)
	case "startswith":
		return parser.textFunction(field, entity.DeviceAMTVersion)
	default:
		return nil, deviceQueryError("expected a supported predicate")
	}
}

func (parser *deviceFilterParser) text() (string, error) {
	if !strings.HasPrefix(parser.token, "'") {
		return "", deviceQueryError("expected a single-quoted string")
	}

	value := strings.ReplaceAll(parser.token[1:len(parser.token)-1], "''", "'")
	parser.next()

	return strings.ToLower(value), nil
}

func (parser *deviceFilterParser) textFunction(operator, field string) (*entity.DeviceFilter, error) {
	if !parser.take("(") || !parser.take(field) || !parser.take(",") {
		return nil, deviceQueryError(fmt.Sprintf("expected %s and a single-quoted string as arguments", field))
	}

	value, err := parser.text()
	if err != nil {
		return nil, err
	}

	if !parser.take(")") {
		return nil, deviceQueryError("expected closing parenthesis")
	}

	return &entity.DeviceFilter{Operator: operator, Field: field, Value: value}, nil
}

func (parser *deviceFilterParser) equality(field string) (*entity.DeviceFilter, error) {
	if !parser.spaced || !parser.take("eq") || !parser.spaced {
		return nil, deviceQueryError(fmt.Sprintf("expected eq after %s", field))
	}

	if field == entity.DeviceLMS {
		value := parser.token
		if !parser.take("true") && !parser.take("false") {
			return nil, deviceQueryError("expected true or false")
		}

		return &entity.DeviceFilter{Operator: "eq", Field: field, Value: value}, nil
	}

	value, err := parser.text()
	if err != nil {
		return nil, err
	}

	if !validDeviceEquality(field, value) {
		return nil, deviceQueryError(fmt.Sprintf("unsupported value for %s", field))
	}

	return &entity.DeviceFilter{Operator: "eq", Field: field, Value: value}, nil
}

func validDeviceEquality(field, value string) bool {
	if field == entity.DeviceSKU {
		return value == "vpro" || value == "ism" || value == "none"
	}

	return value == "acm" || value == "ccm" || value == "notactivated"
}
