// Package recordings provides offline fixtures and the shared timeline parser.
package recordings

import "github.com/proeugene/logfalcon/internal/recordinghealth"

const (
	MaxBytes = recordinghealth.MaxBytes
	product  = recordinghealth.Product
	end      = recordinghealth.EndEvent
)

type Report = recordinghealth.Report
type Recording = recordinghealth.Recording
type Sample = recordinghealth.Sample

func Analyze(data []byte) (Report, error) { return recordinghealth.Analyze(data) }
