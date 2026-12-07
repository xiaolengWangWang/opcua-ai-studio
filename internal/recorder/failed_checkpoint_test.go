package recorder

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"opcua-ai-studio/internal/device"
)

func TestFailureEvidenceIncrementalCheckpoint(t *testing.T) {
	dir:=t.TempDir()
	u,err:=OpenUnifiedDaily(dir);if err!=nil{t.Fatal(err)}
	defer u.Close()
	u.retainFailed([]unifiedItem{{kind:unifiedPacket,packet:device.Event{Time:time.Now(),Raw:[]byte{1}}}},errors.New("disk"))
	u.checkpointFailedEvidence()
	files,err:=filepath.Glob(filepath.Join(dir,"failed-batches","*.json"))
	if err!=nil||len(files)!=1{t.Fatalf("checkpoint not published: %v %v",files,err)}
	u.checkpointFailedEvidence()
	u.retainFailed([]unifiedItem{{kind:unifiedPacket,packet:device.Event{Time:time.Now(),Raw:[]byte{2}}}},errCommitOutcomeUnknown)
	u.checkpointFailedEvidence()
	if err:=u.Close();err==nil{t.Fatal("failure hidden")}
	files,err=filepath.Glob(filepath.Join(dir,"failed-batches","*.json"))
	if err!=nil||len(files)!=2{t.Fatalf("duplicate or missing evidence %v %v",files,err)}
	var n,unknown int
	for _,p:=range files {
		ev,err:=ReadFailedBatchEvidence(p);if err!=nil{t.Fatal(err)}
		for _,r:=range ev.Records{n++;if r.Outcome=="unknown"{unknown++}}
	}
	if n!=2||unknown!=1{t.Fatalf("records=%d unknown=%d",n,unknown)}
}
