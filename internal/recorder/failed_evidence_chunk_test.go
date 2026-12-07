package recorder

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEvidenceEnvelopeSplitsWithoutSkipping(t *testing.T){
	e:=FailedBatchEvidence{Version:1,Records:[]FailedBatchRecord{
		{Target:strings.Repeat("a",800),Outcome:"uncommitted"},
		{Target:strings.Repeat("b",800),Outcome:"unknown"},
		{Target:strings.Repeat("c",800),Outcome:"unknown"},
	}}
	body,n,err:=encodeEvidenceChunk(e,1800)
	if err!=nil||n!=1||len(body)>1800{t.Fatalf("chunk size=%d records=%d error=%v",len(body),n,err)}
	var envelope failedBatchEnvelope
	if err:=json.Unmarshal(body,&envelope);err!=nil{t.Fatal(err)}
	var decoded FailedBatchEvidence
	if err:=json.Unmarshal(envelope.Evidence,&decoded);err!=nil{t.Fatal(err)}
	if len(decoded.Records)!=1||decoded.Records[0].Target!=e.Records[0].Target{t.Fatal("chunk order changed")}
	if _,_,err:=encodeEvidenceChunk(e,100);err==nil{t.Fatal("oversized record silently discarded")}
}
