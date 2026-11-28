package im

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync/atomic"
	"time"
)

// 消息 ID：{毫秒时间戳,13位}-{节点随机串,4hex}-{进程内序号,8位}
// 字符串序即时间序（同毫秒内按节点/序号近似有序），可直接用于 sinceID 增量拉取。
var msgSeq atomic.Uint64

var nodeTag = func() string {
	var b [2]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}()

// NewMessageID 生成全局唯一且按时间有序的消息 ID。
func NewMessageID() string {
	n := msgSeq.Add(1)
	return fmt.Sprintf("%013d-%s-%08d", time.Now().UnixMilli(), nodeTag, n)
}
