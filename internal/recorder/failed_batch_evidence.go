package recorder

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"opcua-ai-studio/internal/device"
)

const maxFailedBatchFile = 128 << 20

// FailedBatchRecord is local diagnostic evidence, not an instruction to replay.
type FailedBatchRecord struct {
	Kind uint8
	Session int64
	SessionUID, Protocol, Target string
	Outcome string
	Packet *device.Event
	Line *Line
	Connection *Connection
	SampleTarget, SampleNode string
	SampleTimes []time.Time
	SampleBits []uint64
	EndAt int64
}
type FailedBatchEvidence struct {
	Version int
	Volume string
	CreatedAt time.Time
	Records []FailedBatchRecord
}
type failedBatchEnvelope struct {
	SHA256 string
	Evidence json.RawMessage
}

// persistFailedBatch checkpoints only previously unsaved retained records.
// A failed write is surfaced by Close. Commit-unknown rows are clearly marked;
// no automatic recovery or replay is performed.
func (u *UnifiedRecorder) persistFailedBatch() (string,error) {
	u.recoveryMu.Lock()
	defer u.recoveryMu.Unlock()
	if u.pendingEvidencePath!="" {return u.finishEvidenceSync()}
	u.writeMu.Lock()
	volume:=filepath.Base(u.path)
	u.writeMu.Unlock()
	u.mu.RLock()
	end:=len(u.failedBatch)
	if end==u.persistedFailed {u.mu.RUnlock();return "",nil}
	if end-u.persistedFailed>unifiedBatchSize {end=u.persistedFailed+unifiedBatchSize}
	e:=FailedBatchEvidence{Version:1,Volume:volume,CreatedAt:time.Now().UTC(),Records:make([]FailedBatchRecord,0,end-u.persistedFailed)}
	for _,it:=range u.failedBatch[u.persistedFailed:end] {
		meta:=u.sessions[it.session]
		r:=FailedBatchRecord{Kind:uint8(it.kind),Session:it.session,SessionUID:meta.uid,Protocol:meta.protocol,Target:meta.target,Outcome:"uncommitted",Line:it.line,Connection:it.conn,EndAt:it.endAt}
		if it.outcomeUnknown {r.Outcome="unknown"}
		if it.kind==unifiedPacket {p:=it.packet;r.Packet=&p}
		if it.block!=nil {
			r.SampleTarget,r.SampleNode=it.block.target,it.block.node
			for _,sample:=range it.block.samples {r.SampleTimes=append(r.SampleTimes,sample.Time);r.SampleBits=append(r.SampleBits,math.Float64bits(sample.Value))}
		}
		e.Records=append(e.Records,r)
	}
	u.mu.RUnlock()
	// This is private local evidence and can contain unredacted raw frames.
	body,count,err:=encodeEvidenceChunk(e,maxFailedBatchFile)
	if err!=nil{return "",err}
	end=u.persistedFailed+count
	dir:=filepath.Join(filepath.Dir(u.root),"failed-batches")
	if err:=os.MkdirAll(dir,0700);err!=nil{return "",err}
	info,err:=os.Lstat(dir);if err!=nil{return "",err}
	if !info.IsDir() || info.Mode()&os.ModeSymlink!=0{return "",errors.New("unsafe failed batch directory")}
	f,err:=os.CreateTemp(dir,".failed-*.tmp");if err!=nil{return "",err}
	tmp:=f.Name()
	defer os.Remove(tmp)
	if _,err=f.Write(body);err!=nil{f.Close();return "",err}
	if err=f.Sync();err!=nil{f.Close();return "",err}
	if err=f.Close();err!=nil{return "",err}
	final:=tmp+".json"
	if err=os.Rename(tmp,final);err!=nil{return "",err}
	u.pendingEvidencePath=final
	u.pendingEvidenceEnd=end
	return u.finishEvidenceSync()
}

// ReadFailedBatchEvidence verifies the checksum and loads evidence for manual
// reconciliation. It never modifies a database.
func ReadFailedBatchEvidence(path string)(FailedBatchEvidence,error){
	var e FailedBatchEvidence
	f,err:=os.Open(path);if err!=nil{return e,err};defer f.Close()
	body,err:=io.ReadAll(io.LimitReader(f,maxFailedBatchFile+1));if err!=nil{return e,err}
	if len(body)>maxFailedBatchFile{return e,errors.New("failed batch evidence exceeds size limit")}
	var envelope failedBatchEnvelope
	if err=json.Unmarshal(body,&envelope);err!=nil{return e,err}
	sum:=sha256.Sum256(envelope.Evidence)
	if hex.EncodeToString(sum[:])!=envelope.SHA256{return e,errors.New("failed batch evidence checksum mismatch")}
	if err=json.Unmarshal(envelope.Evidence,&e);err!=nil{return e,err}
	if e.Version!=1{return e,errors.New("unsupported failed batch evidence version")}
	return e,nil
}

// encodeEvidenceChunk reduces the record count until the complete envelope
// fits. A single oversized record is reported and retained, never skipped.
func encodeEvidenceChunk(e FailedBatchEvidence,limit int)([]byte,int,error){
	for len(e.Records)>0 {
		raw,err:=json.Marshal(e)
		if err!=nil{return nil,0,fmt.Errorf("encode failed batch: %w",err)}
		sum:=sha256.Sum256(raw)
		body,err:=json.Marshal(failedBatchEnvelope{SHA256:hex.EncodeToString(sum[:]),Evidence:raw})
		if err!=nil{return nil,0,err}
		if len(body)<=limit{return body,len(e.Records),nil}
		if len(e.Records)==1{break}
		e.Records=e.Records[:len(e.Records)/2]
	}
	return nil,0,errors.New("single failed batch record exceeds evidence size limit")
}

// Flush all available chunks; stop on failure to avoid a busy retry loop.
func (u *UnifiedRecorder) flushFailedEvidence()error{
	for {
		path,err:=u.persistFailedBatch()
		if err!=nil{return err}
		if path==""{return nil}
	}
}

func (u *UnifiedRecorder) checkpointFailedEvidence() {
	err:=u.flushFailedEvidence()
	u.mu.Lock()
	if err!=nil { u.recoveryErr=err }
	u.mu.Unlock()
}

 // finishEvidenceSync retries the same published file after a directory sync
 // error. The cursor is advanced only once the rename is durable.
func (u *UnifiedRecorder) finishEvidenceSync()(string,error){
	path:=u.pendingEvidencePath
	syncDir:=u.evidenceSync
	if syncDir==nil {syncDir=syncArchiveDirectory}
	if err:=syncDir(filepath.Dir(path));err!=nil{return "",err}
	u.persistedFailed=u.pendingEvidenceEnd
	u.pendingEvidencePath=""
	u.pendingEvidenceEnd=0
	return path,nil
}
