// Package spamlog writes the spam log, one record per classified message
// (REQ-FILT-150..156), and removes records past their retention time.
// Writing is best-effort: every path that classifies mail calls Record
// once the message's fate is settled, and a failed write is logged
// without affecting delivery.
package spamlog
