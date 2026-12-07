package recorder

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestEvidenceSyncFailureRetriesSamePublication(t *testing.T){
	dir:=t.TempDir()
	u,err:=OpenUnifiedDaily(dir);if err!=nil{t.Fatal(err)}
	defer u.Close()
	u.evidenceSync=func(string)error{return errors.New("injected directory sync failure")}
	u.retainFailed([]unifiedItem{{kind:unifiedEndSession,endAt:1}},errors.New("write"))
	if _,err:=u.persistFailedBatch();err==nil{t.Fatal("sync failure hidden")}
	if u.persistedFailed!=0||u.pendingEvidencePath==""{t.Fatal("checkpoint advanced before sync")}
	path:=u.pendingEvidencePath
	u.evidenceSync=func(string)error{return nil}
	got,err:=u.persistFailedBatch()
	if err!=nil||got!=path||u.persistedFailed!=1{t.Fatalf("retry %s %v",got,err)}
	files,err:=ListFailedEvidence(dir)
	if err!=nil||len(files)!=1{t.Fatalf("duplicate evidence %v %v",files,err)}
}

func TestArchivedSameDayVolumeIsNotReopened(t *testing.T){
	dir:=t.TempDir()
	u,err:=OpenUnifiedDaily(dir);if err!=nil{t.Fatal(err)}
	path:=u.Path()
	if err:=u.Close();err!=nil{t.Fatal(err)}
	entry,err:=u.ArchiveVolume(context.Background(),path);if err!=nil{t.Fatal(err)}
	next,err:=OpenUnifiedDaily(dir);if err!=nil{t.Fatal(err)}
	defer next.Close()
	if next.Path()==path{t.Fatal("sealed volume reopened")}
	if err:=verifyGzipSHA256(entry.ArchivePath,entry.SHA256);err!=nil{t.Fatal(err)}
	if filepath.Dir(next.Path())!=dir{t.Fatal("unexpected recording directory")}
}
