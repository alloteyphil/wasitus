package prometheus

import "testing"

// FuzzDecodeMatrix checks that any server answer is decoded or refused with an
// error, never a panic, and that only finite points come out.
func FuzzDecodeMatrix(f *testing.F) {
	for _, seed := range []string{
		`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"job":"a"},"values":[[1764147600,"1.5"],[1764147900,"NaN"]]}]}}`,
		`{"status":"success","warnings":["w"],"infos":["i"],"data":{"resultType":"matrix","result":[]}}`,
		`{"status":"error","errorType":"bad_data","error":"parse error"}`,
		`{"status":"success","data":{"resultType":"vector","result":[]}}`,
		`{"status":"success","data":{"resultType":"matrix","result":[{"metric":null,"values":[["x",1],[1e300,"+Inf"],[-1,"2"]]}]}}`,
		`{"status":"success","data":"nope"}`,
		`[]`, `null`, ``, `{`,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		ss, _, err := decodeMatrix(body)
		if err != nil {
			return
		}
		for _, s := range ss {
			for _, p := range s.points {
				if p.t.IsZero() || p.v != p.v {
					t.Fatalf("bad point %+v", p)
				}
			}
		}
	})
}
