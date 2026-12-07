package recorder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// FailedEvidenceInfo contains only local file metadata, not captured payloads.
type FailedEvidenceInfo struct {
	Name string
	Size int64
	Modified time.Time
}

// ListFailedEvidence discovers published evidence after a restart. Incomplete
// temp files and symbolic links are deliberately excluded; no file is deleted.
func ListFailedEvidence(recordDir string)([]FailedEvidenceInfo,error){
	dir:=filepath.Join(recordDir,"failed-batches")
	info,err:=os.Lstat(dir)
	if os.IsNotExist(err){return nil,nil}
	if err!=nil{return nil,err}
	if !info.IsDir()||info.Mode()&os.ModeSymlink!=0{return nil,errors.New("unsafe evidence directory")}
	entries,err:=os.ReadDir(dir);if err!=nil{return nil,err}
	out:=make([]FailedEvidenceInfo,0)
	for _,entry:=range entries{
		if !validEvidenceName(entry.Name()){continue}
		info,err:=entry.Info();if err!=nil{return nil,err}
		if !info.Mode().IsRegular(){continue}
		out=append(out,FailedEvidenceInfo{entry.Name(),info.Size(),info.ModTime()})
	}
	sort.Slice(out,func(i,j int)bool{
		if out[i].Modified.Equal(out[j].Modified){return out[i].Name>out[j].Name}
		return out[i].Modified.After(out[j].Modified)
	})
	return out,nil
}

func validEvidenceName(name string)bool{
	return name==filepath.Base(name)&&!strings.ContainsAny(name,"/\\:")&&strings.HasPrefix(name,".failed-")&&strings.HasSuffix(name,".tmp.json")
}

// InspectFailedEvidence restricts inspection to published evidence under the
// configured recorder directory, then validates its SHA256 envelope.
func InspectFailedEvidence(recordDir,name string)(FailedBatchEvidence,error){
	var empty FailedBatchEvidence
	if !validEvidenceName(name){return empty,errors.New("invalid evidence filename")}
	dir:=filepath.Join(recordDir,"failed-batches")
	info,err:=os.Lstat(dir);if err!=nil{return empty,err}
	if !info.IsDir()||info.Mode()&os.ModeSymlink!=0{return empty,errors.New("unsafe evidence directory")}
	path:=filepath.Join(dir,name)
	info,err=os.Lstat(path);if err!=nil{return empty,err}
	if !info.Mode().IsRegular()||info.Size()>maxFailedBatchFile{return empty,fmt.Errorf("invalid evidence file: %s",name)}
	return ReadFailedBatchEvidence(path)
}
