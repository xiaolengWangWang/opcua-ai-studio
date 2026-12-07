package recorder

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedEvidenceDiscoveryAfterRestart(t *testing.T){
	dir:=t.TempDir()
	u,err:=OpenUnifiedDaily(dir);if err!=nil{t.Fatal(err)}
	u.retainFailed([]unifiedItem{{kind:unifiedEndSession,endAt:123}},errors.New("injected failure"))
	if err:=u.Close();err==nil{t.Fatal("failure hidden")}
	if err:=os.WriteFile(filepath.Join(dir,"failed-batches",".failed-unfinished.tmp"),[]byte("partial"),0600);err!=nil{t.Fatal(err)}
	list,err:=ListFailedEvidence(dir);if err!=nil||len(list)!=1{t.Fatalf("list %v %v",list,err)}
	ev,err:=InspectFailedEvidence(dir,list[0].Name);if err!=nil||len(ev.Records)!=1||ev.Records[0].EndAt!=123{t.Fatalf("inspect %+v %v",ev,err)}
	if _,err:=InspectFailedEvidence(dir,"../other.json");err==nil{t.Fatal("unsafe path accepted")}
	if err:=os.WriteFile(filepath.Join(dir,"failed-batches",list[0].Name),[]byte("{}"),0600);err!=nil{t.Fatal(err)}
	if _,err:=InspectFailedEvidence(dir,list[0].Name);err==nil{t.Fatal("corrupted evidence accepted")}
}
