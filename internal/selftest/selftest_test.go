package selftest

import (
	"crypto/sha256"
	"fmt"
	"testing"
	"time"

	"meshsim/internal/model"
	"meshsim/internal/payload"
	"meshsim/internal/scenario"
)

// fullRun 跑完整月模拟，返回报告输入所需的全部可观测结果的指纹。
func fullRun(t *testing.T) (string, *Report, *scenario.Builder, *Keeper) {
	t.Helper()
	b := scenario.Build()
	k := &Keeper{}
	b.Eng.SetHook(func(rec *model.CallRecord) { k.Records = append(k.Records, rec) })
	t0, _ := time.Parse(time.RFC3339, scenario.StartAt)
	b.Clk.Advance(t0.AddDate(0, 0, scenario.MonthDays))

	h := sha256.New()
	for _, r := range k.Records {
		fmt.Fprintf(h, "%d|%d|%s|%s|%s|%v|%v|%s|%d|%d|%d\n",
			r.Seq, r.Time.UnixNano(), r.CallerProg, r.Service, r.ToStation,
			r.CrossSite, r.Success, r.Err, r.RawBytes, r.CompressedBytes, r.ResponseHash)
	}
	return fmt.Sprintf("%x", h.Sum(nil)), buildReport(b, k), b, k
}

// TestDeterminism 同种子多次运行，逐笔调用指纹必须完全相同。
func TestDeterminism(t *testing.T) {
	first, _, _, _ := fullRun(t)
	for i := 0; i < 4; i++ {
		fp, _, _, _ := fullRun(t)
		if fp != first {
			t.Fatalf("第 %d 次运行与首次结果不一致，模拟存在非确定性", i+1)
		}
	}
}

// TestSelfTestAllPass 八项核对必须全部通过。
func TestSelfTestAllPass(t *testing.T) {
	_, rep, _, _ := fullRun(t)
	if !rep.AllPass {
		for _, c := range rep.Checks {
			if !c.Pass {
				t.Errorf("核对未通过: %s — %s", c.Name, c.Detail)
			}
		}
	}
}

// TestScale 规模符合“几十个服务、数百个实例”的设定。
func TestScale(t *testing.T) {
	b := scenario.Build()
	if len(b.Catalog) < 30 {
		t.Errorf("服务数 %d 不足几十个", len(b.Catalog))
	}
	if len(b.State.Instances) < 150 {
		t.Errorf("实例数 %d 不足数百个", len(b.State.Instances))
	}
	if len(b.State.Stations) != 3 {
		t.Errorf("观测站应为 3 个，实际 %d", len(b.State.Stations))
	}
}

// TestPayloadDeterministic 同服务同入参，载荷与执行站无关，逐字节一致。
func TestPayloadDeterministic(t *testing.T) {
	params := map[string]string{"q": "m31", "ra": "10.68", "dec": "41.27"}
	a := payload.Build("star-catalog", "hq", params, 32)
	b := payload.Build("star-catalog", "plateau", params, 32)
	c := payload.Build("star-catalog", "coast", params, 32)
	if string(a) != string(b) || string(b) != string(c) {
		t.Fatal("同一服务同一入参在不同站执行的载荷不一致")
	}
}

// TestGzipRoundTrip 压缩→解压逐字节还原。
func TestGzipRoundTrip(t *testing.T) {
	raw := payload.Build("image-archive", "hq", map[string]string{"q": "x"}, 64)
	gz, err := payload.Gzip(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(gz) >= len(raw) {
		t.Fatalf("压缩后未变小: raw=%d gz=%d", len(raw), len(gz))
	}
	back, err := payload.Gunzip(gz)
	if err != nil {
		t.Fatal(err)
	}
	if string(back) != string(raw) {
		t.Fatal("解压内容与原始载荷逐字节不同")
	}
}
