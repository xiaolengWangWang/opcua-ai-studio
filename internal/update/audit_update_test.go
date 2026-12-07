package update
import ("archive/zip"; "os"; "path/filepath"; "testing")
func TestAuditRejectsDuplicateUpdateEntries(t *testing.T) {
 dir:=t.TempDir()
 pkg:=filepath.Join(dir,"p.zip")
 f,err:=os.Create(pkg);if err!=nil{t.Fatal(err)}
 z:=zip.NewWriter(f)
 for _,name:=range []string{"a/OPCUAAIStudio.exe","b/OPCUAAIStudio.exe"} {w,err:=z.Create(name);if err!=nil{t.Fatal(err)};if _,err=w.Write([]byte("x"));err!=nil{t.Fatal(err)}}
 if err:=z.Close();err!=nil{t.Fatal(err)};if err:=f.Close();err!=nil{t.Fatal(err)}
 exe:=filepath.Join(dir,"OPCUAAIStudio.exe")
 if err:=os.WriteFile(exe,[]byte("old"),0600);err!=nil{t.Fatal(err)}
 if err:=Install(pkg,exe);err==nil{t.Fatal("duplicate accepted")}
 if b,err:=os.ReadFile(exe);err!=nil||string(b)!="old"{t.Fatalf("target changed: %v",err)}
}
