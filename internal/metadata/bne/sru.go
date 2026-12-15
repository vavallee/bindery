package bne

import (
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
)

const (
	// maxResponseBytes caps the body handed to the XML decoder. A page of 50
	// records was about 430 KiB when measured. A body cut off here fails to
	// decode and is reported as an error, never read as a short result.
	maxResponseBytes = 8 << 20
	// maxXMLDepth bounds element nesting in a response. A real SRU response
	// nests about eight deep; without a bound a body of nested elements grows
	// the decoder's element stack to many times its own size.
	maxXMLDepth = 64
)

// errTooDeep reports a response nested deeper than maxXMLDepth.
var errTooDeep = errors.New("bne: response elements nest deeper than any SRU response")

// sruResponse is an SRU 1.2 searchRetrieveResponse. Element names are matched
// on their local name and every field is optional.
type sruResponse struct {
	XMLName            xml.Name        `xml:"searchRetrieveResponse"`
	NumberOfRecords    string          `xml:"numberOfRecords"`
	Records            []sruRecord     `xml:"records>record"`
	NextRecordPosition string          `xml:"nextRecordPosition"`
	Diagnostics        []sruDiagnostic `xml:"diagnostics>diagnostic"`
}

// next is nextRecordPosition, or 0 when there is no further page.
func (r *sruResponse) next() int {
	n, err := strconv.Atoi(strings.TrimSpace(r.NextRecordPosition))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

type sruRecord struct {
	Data struct {
		Record marcRecord `xml:"record"`
	} `xml:"recordData"`
}

type sruDiagnostic struct {
	URI     string `xml:"uri"`
	Details string `xml:"details"`
	Message string `xml:"message"`
}

// marcRecord is one MARC21 slim record.
type marcRecord struct {
	Leader        string         `xml:"leader"`
	ControlFields []controlField `xml:"controlfield"`
	DataFields    []dataField    `xml:"datafield"`
}

type controlField struct {
	Tag   string `xml:"tag,attr"`
	Value string `xml:",chardata"`
}

type dataField struct {
	Tag       string     `xml:"tag,attr"`
	Ind2      string     `xml:"ind2,attr"`
	Subfields []subfield `xml:"subfield"`
}

type subfield struct {
	Code  string `xml:"code,attr"`
	Value string `xml:",chardata"`
}

// controlField returns the field's value untrimmed: 008 is positional.
func (r marcRecord) controlField(tag string) string {
	for _, cf := range r.ControlFields {
		if cf.Tag == tag {
			return cf.Value
		}
	}
	return ""
}

func (r marcRecord) fields(tag string) []dataField {
	var out []dataField
	for _, df := range r.DataFields {
		if df.Tag == tag {
			out = append(out, df)
		}
	}
	return out
}

// first returns the first $code of the first field tagged tag that has one.
func (r marcRecord) first(tag, code string) string {
	for _, df := range r.DataFields {
		if df.Tag != tag {
			continue
		}
		if v := df.first(code); v != "" {
			return v
		}
	}
	return ""
}

func (df dataField) first(code string) string {
	for _, sf := range df.Subfields {
		if sf.Code == code {
			if v := strings.TrimSpace(sf.Value); v != "" {
				return v
			}
		}
	}
	return ""
}

func (df dataField) all(code string) []string {
	var out []string
	for _, sf := range df.Subfields {
		if sf.Code == code {
			if v := strings.TrimSpace(sf.Value); v != "" {
				out = append(out, v)
			}
		}
	}
	return out
}

// decodeXML decodes r with element nesting bounded by maxXMLDepth.
func decodeXML(r io.Reader, out any) error {
	return xml.NewTokenDecoder(&depthLimiter{d: xml.NewDecoder(r), max: maxXMLDepth}).Decode(out)
}

// depthLimiter passes tokens through and fails once elements nest deeper than
// max.
type depthLimiter struct {
	d     *xml.Decoder
	depth int
	max   int
}

func (l *depthLimiter) Token() (xml.Token, error) {
	tok, err := l.d.Token()
	switch tok.(type) {
	case xml.StartElement:
		l.depth++
		if l.depth > l.max {
			return nil, errTooDeep
		}
	case xml.EndElement:
		l.depth--
	}
	return tok, err
}
