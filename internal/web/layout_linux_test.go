package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exercise the embedded UI in real CSS pixels without connecting to a device.
// Chrome is preinstalled on the Linux x64 CI runner.
func TestCompactBrowserLayout(t *testing.T) {
	chrome, err := exec.LookPath("google-chrome")
	if err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" && runtime.GOARCH == "amd64" {
			t.Fatal("Chrome required on the Linux x64 CI runner")
		}
		t.Skip("Google Chrome unavailable")
	}
	page, err := os.ReadFile("static/index.html")
	if err != nil {
		t.Fatal(err)
	}
	// Reproduce the pre-release page that lacked the count badge.
	legacy := strings.Replace(string(page), "</body>", `<script>document.getElementById("result-badge").remove()</script></body>`, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/frame", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(strings.Replace(legacy, "<head>", "<head><script>window.fetch=async()=>({ok:true,json:async()=>({state:{state:'connected',nodes:[{node_id:'i=1'},{node_id:'i=2'}],results:[{display_name:'Test',address:{node_id:'ns=2;s='+'X'.repeat(150)},quality:'UNCERTAIN'}]}})})</script>", 1)))
	})
	mux.HandleFunc("/layout", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(`<!doctype html><meta charset="utf-8"><body><iframe src="/frame"></iframe>
<script>
const frame = document.querySelector('iframe')
window.onload = () => {
  let size
  try {
    const d = frame.contentDocument, q = s => d.querySelector(s)
    const check = (ok, message) => { if (!ok) throw Error(message) }
    const fits = el => el.scrollWidth <= el.clientWidth + 1
    for (const [w,h] of [[1366,768],[1024,650],[800,600],[800,480],[640,400],[480,360],[360,320]]) {
      size = w+'x'+h
      frame.width=w; frame.height=h
      const root = d.documentElement
      check(root.clientWidth > 0 && root.clientWidth <= w, 'invalid viewport')
      check(q('#result-badge')?.textContent==='1' && q('#notice').hidden && q('#results-body tr'), 'status rendering')
      for (const s of ['.connection-main','.refresh-controls','.operations','.tool-tabs','.toolbar-actions']) {
        check(fits(q(s)), 'controls overflow '+s)
      }
      if (w>=800) {
        check(q('.table-wrap').getBoundingClientRect().top < h-90, 'table below fold')
        check(fits(q('.table-wrap')), 'wide table')
      }
      check(d.querySelectorAll('.menu-trigger').length===8, 'desktop menu groups')
      for (const trigger of d.querySelectorAll('.menu-trigger')) {
        trigger.click()
        const box=trigger.nextElementSibling.getBoundingClientRect()
        check(box.left>=0 && box.right<=w && box.bottom<=h && box.width>0, trigger.textContent+' menu')
        trigger.click()
      }
      for (const kind of ['卡片','树状','表格']) {
        q('#view').value=kind
        q('#view').dispatchEvent(new Event('change'))
        check(fits(root) && q('#alternate').hidden===(kind==='表格'),kind+' view')
      }
      q('#fold').click()
      check(q('.operations').hidden && fits(root), 'fold')
      q('#fold').click()
      const menu=q('.tool-menu')
      menu.open=true; q('.advanced').open=true
      const panel=q('.tool-menu-panel'), box=panel.getBoundingClientRect()
      check(box.left>=0 && box.bottom<=h && fits(panel), 'settings clipped '+[box.left, box.bottom, panel.scrollWidth, panel.clientWidth])
      menu.open=false
      q('.write-settings').open=true
      check(fits(q('.write-fields')), 'write fields clipped')
      check(fits(root), 'page overflow '+[root.clientWidth,root.scrollWidth,...Array.from(d.querySelectorAll('body *')).filter(el=>el.getBoundingClientRect().right>root.clientWidth+1).slice(0,6).map(el=>el.id||el.className||el.tagName)])
      q('.write-settings').open=false
      for (const tab of ['browser','logs','results']) {
        q('#tab-'+tab).click()
        check(!q('#panel-'+tab).hidden && fits(root), tab+' tab')
      }
      const dialog=q('#write-dialog')
      dialog.showModal()
      check(dialog.offsetHeight<=h && fits(dialog), 'write confirmation')
      dialog.close()
      check(fits(root), 'page overflow: '+root.scrollWidth+' / '+root.clientWidth)
    }
    q('#read-nodes').value='A\nB'
    const mode=q('#read-mode')
    mode.value='single'; mode.dispatchEvent(new Event('change'))
    q('#read-nodes').value='C'
    mode.value='batch'; mode.dispatchEvent(new Event('change'))
    check(q('#read-nodes').value==='A\nB','batch draft overwritten')
    q('#all-nodes').click()
    check(!q('#read-selected').disabled && d.querySelectorAll('.node-row input:checked').length===2,'select all nodes')
    q('th .sort').click()
    check(q('th').getAttribute('aria-sort')==='ascending','sort')
    q('#filter').value='Test'
    q('#filter').dispatchEvent(new Event('input'))
    q('#view').value='卡片'; q('#view').dispatchEvent(new Event('change'))
    check(q('#filter').value==='Test' && q('#alternate article'),'view filter')
    document.body.textContent = 'layout-ok'
  } catch (e) { document.body.textContent = 'layout-error '+size+' '+e.message }
}
</script>`))
	})
	mux.Handle("/", http.FileServer(http.Dir("static")))
	server := httptest.NewServer(mux)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, chrome, "--headless", "--disable-gpu", "--no-first-run",
		"--user-data-dir="+t.TempDir(), "--dump-dom", server.URL+"/layout").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "<body>layout-ok</body>") {
		t.Fatalf("compact layout: %v: %s", err, out[max(0, len(out)-1800):])
	}
}
