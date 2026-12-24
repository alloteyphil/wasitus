package loki

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"unicode"
)

func FuzzDecodeStreams(f *testing.F) {
	for _, name := range []string{"formats.json", "metric.json"} {
		body, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(body)
	}
	f.Add([]byte(`{"status":"success","data":{"resultType":"streams","result":[{"stream":null,"values":[["1","x"],[],[null,null]]}]}}`))
	f.Add([]byte(`{"status":"success","data":{"resultType":"streams"}}`))
	f.Add([]byte(`no org id`))
	f.Add([]byte(`{"error":"x","message":""}`))

	c, err := NewClient(Options{URL: "http://loki.test", PeerField: "peer"}, nil)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		_ = checkStatus(400, body)
		p, err := decodeStreams(body)
		if err != nil {
			return
		}
		if len(p.entries) > p.total {
			t.Fatalf("%d entries of %d", len(p.entries), p.total)
		}
		for _, e := range p.entries {
			_ = c.sample(e)
		}
	})
}

// FuzzSample reads arbitrary lines, most of them from outside software. The
// result must be printable on one line and the same every time.
func FuzzSample(f *testing.F) {
	f.Add("plain", "")
	f.Add(`{"msg":"a","error":{"message":"b"},"peer":"https://u:p@mockpay/x"}`, "boom")
	f.Add(`{"a.b":1,"a_b":2,"a":{"b":3}}`, "\x1b[31mred")
	f.Add(`{"msg":`, "\x00")

	c, err := NewClient(Options{URL: "http://loki.test", PeerField: "peer"}, nil)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, line, detail string) {
		e := entry{time: t0, line: line, labels: map[string]string{"error": detail, "service_name": detail}}
		s := c.sample(e)
		if !reflect.DeepEqual(s, c.sample(e)) {
			t.Fatal("two readings differ")
		}
		for _, v := range []string{s.Message, s.Service, s.Peer, s.ExceptionType} {
			for _, r := range v {
				if unicode.IsControl(r) {
					t.Fatalf("control character in %q", v)
				}
			}
		}
	})
}
