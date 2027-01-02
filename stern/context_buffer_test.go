package stern

import (
	"reflect"
	"strings"
	"testing"
)

func TestNewLineContext(t *testing.T) {
	if got := newLineContext(0, 0); got != nil {
		t.Fatalf("expected nil for (0, 0), got %+v", got)
	}
	if got := newLineContext(-1, 0); got != nil {
		t.Fatalf("expected nil for (-1, 0), got %+v", got)
	}
	if got := newLineContext(2, 0); got == nil || got.before != 2 || len(got.buf) != 0 {
		t.Fatalf("expected before=2 with empty buffer, got %+v", got)
	}
	if got := newLineContext(0, 2); got == nil || len(got.buf) != 0 {
		t.Fatalf("expected empty buffer for after-only, got %+v", got)
	}
}

func TestLineContextProcess(t *testing.T) {
	type line struct {
		content string
		ts      string
	}

	tests := []struct {
		name   string
		before int
		after  int
		lines  []line
		want   []line
	}{
		{
			name:   "before only with ring buffer wrap-around",
			before: 2,
			after:  0,
			lines: []line{
				{"l1", "t1"},
				{"l2", "t2"},
				{"l3", "t3"},
				{"ERR 4", "t4"},
				{"l5", "t5"},
				{"l6", "t6"},
				{"l7", "t7"},
				{"ERR 8", "t8"},
				{"l9", "t9"},
			},
			want: []line{
				{"l2", "t2"},
				{"l3", "t3"},
				{"ERR 4", "t4"},
				{"l6", "t6"},
				{"l7", "t7"},
				{"ERR 8", "t8"},
			},
		},
		{
			name:   "before only with match near start",
			before: 3,
			after:  0,
			lines: []line{
				{"l1", "t1"},
				{"ERR 2", "t2"},
				{"l3", "t3"},
			},
			want: []line{
				{"l1", "t1"},
				{"ERR 2", "t2"},
			},
		},
		{
			name:   "after only with EOF before window ends",
			before: 0,
			after:  3,
			lines: []line{
				{"l1", "t1"},
				{"ERR 2", "t2"},
				{"l3", "t3"},
			},
			want: []line{
				{"ERR 2", "t2"},
				{"l3", "t3"},
			},
		},
		{
			name:   "overlapping matches extend after window without duplicates",
			before: 2,
			after:  2,
			lines: []line{
				{"l1", "t1"},
				{"l2", "t2"},
				{"ERR 3", "t3"},
				{"l4", "t4"},
				{"ERR 5", "t5"},
				{"l6", "t6"},
				{"l7", "t7"},
				{"l8", "t8"},
			},
			want: []line{
				{"l1", "t1"},
				{"l2", "t2"},
				{"ERR 3", "t3"},
				{"l4", "t4"},
				{"ERR 5", "t5"},
				{"l6", "t6"},
				{"l7", "t7"},
			},
		},
		{
			name:   "match right after after-context does not duplicate printed lines",
			before: 2,
			after:  2,
			lines: []line{
				{"l1", "t1"},
				{"ERR 2", "t2"},
				{"l3", "t3"},
				{"l4", "t4"},
				{"ERR 5", "t5"},
				{"l6", "t6"},
			},
			want: []line{
				{"l1", "t1"},
				{"ERR 2", "t2"},
				{"l3", "t3"},
				{"l4", "t4"},
				{"ERR 5", "t5"},
				{"l6", "t6"},
			},
		},
		{
			name:   "adjacent non-overlapping matches with gap smaller than before",
			before: 2,
			after:  1,
			lines: []line{
				{"ERR 1", "t1"},
				{"l2", "t2"},
				{"l3", "t3"},
				{"ERR 4", "t4"},
				{"l5", "t5"},
				{"l6", "t6"},
			},
			want: []line{
				{"ERR 1", "t1"},
				{"l2", "t2"},
				{"l3", "t3"},
				{"ERR 4", "t4"},
				{"l5", "t5"},
			},
		},
		{
			name:   "consecutive matches",
			before: 2,
			after:  1,
			lines: []line{
				{"l1", "t1"},
				{"ERR 2", "t2"},
				{"ERR 3", "t3"},
				{"l4", "t4"},
				{"l5", "t5"},
			},
			want: []line{
				{"l1", "t1"},
				{"ERR 2", "t2"},
				{"ERR 3", "t3"},
				{"l4", "t4"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lc := newLineContext(tt.before, tt.after)
			var got []line
			emit := func(content, ts string) {
				got = append(got, line{content: content, ts: ts})
			}
			for _, l := range tt.lines {
				lc.process(l.content, l.ts, strings.HasPrefix(l.content, "ERR"), emit)
			}
			if !reflect.DeepEqual(tt.want, got) {
				t.Errorf("expected %v, got %v", tt.want, got)
			}
		})
	}
}
