package recorder

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func TestFailedBatchEvidenceOnClose(t *testing.T) {
	dir:=t.TempDir()
	u,err:=OpenUnifiedDaily(dir);if err!=nil{t.Fatal(err)}
	u.retainFailed([]unifiedItem{{kind:unifiedPacket,packet:device.Event{Time:time.Now(),Raw:[]byte{1,2,3}}}},errors.New("test disk failure"))
	u.retainFailed([]unifiedItem{{kind:unifiedPacket,packet:device.Event{Time:time.Now(),Raw:[]byte{4}}}},errCommitOutcomeUnknown)
	if err:=u.Close();err==nil{t.Fatal("write failure hidden")}
	files,err:=filepath.Glob(filepath.Join(dir,"failed-batches","*.json"))
	if err!=nil||len(files)!=1{t.Fatalf("evidence files %v %v",files,err)}
	e,err:=ReadFailedBatchEvidence(files[0]);if err!=nil{t.Fatal(err)}
	if len(e.Records)!=2||e.Records[0].Outcome!="uncommitted"||e.Records[1].Outcome!="unknown"||len(e.Records[0].Packet.Raw)!=3{t.Fatalf("unexpected evidence: %+v",e)}
	if err:=os.WriteFile(files[0],[]byte(`{"SHA256":"wrong","Evidence":{}}`),0600);err!=nil{t.Fatal(err)}
	if _,err:=ReadFailedBatchEvidence(files[0]);err==nil{t.Fatal("tampered evidence accepted")}
}
