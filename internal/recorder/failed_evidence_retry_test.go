package recorder

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEvidenceCheckpointRetryAfterDirectoryFailure(t *testing.T){
	dir:=t.TempDir()
	u,err:=OpenUnifiedDaily(dir);if err!=nil{t.Fatal(err)}
	defer u.Close()
	block:=filepath.Join(dir,"failed-batches")
	if err:=os.WriteFile(block,[]byte("blocked"),0600);err!=nil{t.Fatal(err)}
	u.retainFailed([]unifiedItem{{kind:unifiedEndSession,endAt:321}},errors.New("injected write failure"))
	u.checkpointFailedEvidence()
	if u.persistedFailed!=0||u.recoveryErr==nil{t.Fatal("failed checkpoint marked persisted")}
	if err:=os.Remove(block);err!=nil{t.Fatal(err)}
	u.checkpointFailedEvidence()
	u.checkpointFailedEvidence()
	files,err:=ListFailedEvidence(dir);if err!=nil||len(files)!=1{t.Fatalf("evidence files %v %v",files,err)}
	ev,err:=InspectFailedEvidence(dir,files[0].Name);if err!=nil||len(ev.Records)!=1||ev.Records[0].EndAt!=321{t.Fatalf("evidence %+v %v",ev,err)}
}
