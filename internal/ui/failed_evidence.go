package ui

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"
	"opcua-ai-studio/internal/recorder"
)

// A low-frequency, read-only diagnostic view. Never display raw credentials,
// payloads or offer replay; the operator must reconcile uncertain commits.
func (d *Desktop) failedEvidenceDialog(){
	var files []recorder.FailedEvidenceInfo
	d.background(func()(err error){files,err=d.controller.FailedEvidenceFiles();return err},func(){
		if len(files)==0{dialog.ShowInformation("失败批次证据","没有已发布的失败批次证据。",d.win);return}
		options:=make([]string,len(files))
		names:=make(map[string]string,len(files))
		for i,f:=range files{
			options[i]=fmt.Sprintf("%s · %d 字节 · %s",f.Modified.Local().Format("2006-01-02 15:04:05"),f.Size,f.Name)
			names[options[i]]=f.Name
		}
		detail:=widget.NewLabel("选择文件后校验 SHA256 并查看统计。")
		detail.Wrapping=fyne.TextWrapWord;detail.Selectable=true
		selectFile:=widget.NewSelect(options,nil)
		verify:=widget.NewButton("校验并查看",nil)
		verify.Disable()
		selectFile.OnChanged=func(choice string){if names[choice]!=""{verify.Enable()}else{verify.Disable()}}
		verify.OnTapped=func(){
			choice:=selectFile.Selected;name:=names[choice]
			if name==""{return}
			verify.Disable()
			var ev recorder.FailedBatchEvidence
			var inspectErr error
			d.background(func()error{ev,inspectErr=d.controller.InspectFailedEvidence(name);return nil},func(){
				verify.Enable()
				if selectFile.Selected!=choice{return}
				if inspectErr!=nil{detail.SetText("证据校验失败："+inspectErr.Error());return}
				var unknown,uncommitted,other int
				for _,r:=range ev.Records{switch r.Outcome{case "unknown":unknown++;case "uncommitted":uncommitted++;default:other++}}
				var b strings.Builder
				fmt.Fprintf(&b,"SHA256 校验通过\n数据库卷：%s\n证据时间：%s\n记录总数：%d\n未提交：%d\n提交结果未知：%d\n其他：%d\n\n仅供人工核对，禁止自动重放。",ev.Volume,ev.CreatedAt.Local().Format("2006-01-02 15:04:05"),len(ev.Records),uncommitted,unknown,other)
				detail.SetText(b.String())
			})
		}
		note:=widget.NewLabel("恢复证据仅在本机查看；不会修改数据库或重新发送控制指令。")
		note.Wrapping=fyne.TextWrapWord
		box:=dialog.NewCustom("失败批次证据","关闭",container.NewBorder(container.NewVBox(note,container.NewBorder(nil,nil,nil,verify,selectFile)),nil,nil,nil,container.NewVScroll(detail)),d.win)
		box.Resize(fyne.NewSize(800,420));box.Show()
	})
}
