//   Copyright 2016 Wercker Holding BV
//
//   Licensed under the Apache License, Version 2.0 (the "License");
//   you may not use this file except in compliance with the License.
//   You may obtain a copy of the License at
//
//       http://www.apache.org/licenses/LICENSE-2.0
//
//   Unless required by applicable law or agreed to in writing, software
//   distributed under the License is distributed on an "AS IS" BASIS,
//   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
//   See the License for the specific language governing permissions and
//   limitations under the License.

package stern

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"sync/atomic"

	"github.com/pkg/errors"

	"golang.org/x/sync/errgroup"
	"golang.org/x/time/rate"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/klog/v2"
	"k8s.io/utils/ptr"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// Run starts the main run loop
func Run(ctx context.Context, client kubernetes.Interface, config *Config) error {
	var namespaces []string
	// A specific namespace is ignored if all-namespaces is provided
	if config.AllNamespaces {
		namespaces = []string{""}
	} else {
		namespaces = config.Namespaces
		if len(namespaces) == 0 && !config.Stdin {
			return errors.New("no namespace specified")
		}
	}

	var sinceSeconds *int64
	// A zero --since sets no time limit, as in kubectl logs
	if config.Since != 0 {
		sinceSeconds = ptr.To[int64](int64(config.Since.Seconds()))
	}

	newTailOptions := func() *TailOptions {
		return &TailOptions{
			Timestamps:      config.Timestamps,
			TimestampFormat: config.TimestampFormat,
			Location:        config.Location,
			SinceSeconds:    sinceSeconds,
			Exclude:         config.Exclude,
			Include:         config.Include,
			BeforeContext:   config.BeforeContext,
			AfterContext:    config.AfterContext,
			Highlight:       config.Highlight,
			Namespace:       config.AllNamespaces || len(namespaces) > 1,
			TailLines:       config.TailLines,
			Follow:          config.Follow,
			OnlyLogLines:    config.OnlyLogLines,
		}
	}
	newTail := func(t *Target) *Tail {
		return NewTail(client.CoreV1(), t.Pod, t.Container, config.Template, config.Out, config.ErrOut, newTailOptions(), config.DiffContainer)
	}

	if config.Stdin {
		tail := NewFileTail(config.Template, os.Stdin, config.Out, config.ErrOut, newTailOptions())
		return tail.Start()
	}

	var resource struct {
		kind string
		name string
	}
	if config.Resource != "" {
		parts := strings.Split(config.Resource, "/")
		if len(parts) != 2 {
			return errors.New("resource must be specified in the form \"<resource>/<name>\"")
		}
		resource.kind, resource.name = parts[0], parts[1]
		if PodMatcher.Matches(resource.kind) {
			// Pods might have no labels or share the same labels,
			// so we use an exact match instead. The name is quoted because
			// pod names may contain dots.
			config.PodQuery = regexp.MustCompile("^" + regexp.QuoteMeta(resource.name) + "$")
		}
	}

	filter := newTargetFilter(targetFilterConfig{
		podFilter:              config.PodQuery,
		excludePodFilter:       config.ExcludePodQuery,
		containerFilter:        config.ContainerQuery,
		containerExcludeFilter: config.ExcludeContainerQuery,
		condition:              config.Condition,
		initContainers:         config.InitContainers,
		ephemeralContainers:    config.EphemeralContainers,
		containerStates:        config.ContainerStates,
	})

	if !config.Follow {
		var eg errgroup.Group
		eg.SetLimit(config.MaxLogRequests)
		for _, n := range namespaces {
			selector, err := chooseSelector(ctx, client, n, resource.kind, resource.name, config.LabelSelector)
			if err != nil {
				return err
			}
			targets, err := ListTargets(ctx,
				client.CoreV1().Pods(n),
				selector,
				config.FieldSelector,
				filter,
			)
			if err != nil {
				return err
			}
			for _, t := range targets {
				t := t
				eg.Go(func() error {
					tail := newTail(t)
					defer tail.Close()
					return tail.Start(ctx)
				})
			}
		}
		return eg.Wait()
	}

	cancelMap := sync.Map{}
	eg, nctx := errgroup.WithContext(ctx)
	var numRequests atomic.Int64
	for _, n := range namespaces {
		selector, err := chooseSelector(nctx, client, n, resource.kind, resource.name, config.LabelSelector)
		if err != nil {
			return err
		}
		a, d, err := WatchTargets(nctx,
			client.CoreV1().Pods(n),
			selector,
			config.FieldSelector,
			filter,
		)
		if err != nil {
			return errors.Wrap(err, "failed to set up watch")
		}

		eg.Go(func() error {
			for {
				select {
				case target, ok := <-a:
					if !ok {
						return fmt.Errorf("lost watch connection")
					}
					// A pod that leaves the selector is reported as deleted, and
					// as added when it comes back. The tail of its container may
					// still be running, and a second one would repeat every line.
					if entry, ok := cancelMap.Load(target.GetID()); ok && entry.(*tailCancel).containerID == target.containerID {
						continue
					}
					numRequests.Add(1)
					if numRequests.Load() > int64(config.MaxLogRequests) {
						return fmt.Errorf(
							"stern reached the maximum number of log requests (%d),"+
								" use --max-log-requests to increase the limit",
							config.MaxLogRequests)
					}
					ctx, cancel := context.WithCancel(nctx)
					// A restarted container replaces the entry of the previous
					// one, whose tail may still be ending. The entry is a pointer
					// so that the previous tail removes only its own entry.
					entry := &tailCancel{containerID: target.containerID, cancel: cancel}
					cancelMap.Store(target.GetID(), entry)
					go func() {
						tailTarget(ctx, target, filter, newTail, config.ErrOut)
						numRequests.Add(-1)
						cancel()
						cancelMap.CompareAndDelete(target.GetID(), entry)
					}()
				case target := <-d:
					if entry, ok := cancelMap.LoadAndDelete(target.GetID()); ok {
						entry.(*tailCancel).cancel()
					}
				case <-nctx.Done():
					return nil
				}
			}
		})
	}
	return eg.Wait()
}

type tailCancel struct {
	containerID string
	cancel      context.CancelFunc
}

var (
	// endedStreamGracePeriod is how long to wait for the pod watch to report
	// the end of a container after its log stream has ended.
	endedStreamGracePeriod = 5 * time.Second
	// targetPollInterval is how often to check the state from the pod watch.
	targetPollInterval = 250 * time.Millisecond
)

// tailTarget follows the logs of the container of target until it ends.
func tailTarget(ctx context.Context, target *Target, filter *targetFilter, newTail func(*Target) *Tail, errOut io.Writer) {
	// We use a rate limiter to prevent a burst of retries.
	// It also enables us to retry immediately, in most cases,
	// when it is disconnected on the way.
	limiter := rate.NewLimiter(rate.Every(time.Second*20), 2)
	var resumeRequest *ResumeRequest
	for attempt := 0; ; attempt++ {
		if err := limiter.Wait(ctx); err != nil {
			fmt.Fprintf(errOut, "failed to retry: %v\n", err)
			return
		}
		tail := newTail(target)
		var err error
		if attempt == 0 {
			err = tail.Start(ctx)
		} else {
			err = reconnectTail(ctx, tail, resumeRequest, filter, target)
		}
		tail.Close()
		if resumeReq := tail.GetResumeRequest(); resumeReq != nil {
			resumeRequest = resumeReq
		}
		if err == nil {
			// The log stream ends when the container terminates, but also when
			// the kubelet restarts or the connection is closed on the way.
			if !stillRunning(ctx, filter, target) {
				return
			}
			klog.V(7).InfoS("Log stream ended while the container is running, resuming", "target", target.GetID())
			continue
		}
		if !filter.isActive(target) {
			fmt.Fprintf(errOut, "failed to tail: %v\n", err)
			return
		}
		fmt.Fprintf(errOut, "failed to tail: %v, will retry\n", err)
	}
}

// stillRunning reports whether the container of target is still running after
// its log stream has ended. The stream usually ends before the pod watch
// reports the terminated container, so it waits for the grace period.
func stillRunning(ctx context.Context, filter *targetFilter, target *Target) bool {
	grace := time.NewTimer(endedStreamGracePeriod)
	defer grace.Stop()
	poll := time.NewTicker(targetPollInterval)
	defer poll.Stop()
	for {
		if ctx.Err() != nil || !filter.isRunning(target) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-grace.C:
			return filter.isRunning(target)
		case <-poll.C:
		}
	}
}

// reconnectTail tails the container of target again after its stream has
// ended, and stops it when the pod watch sees a newer container with the same
// name. The log endpoint serves the logs of the current container, so a new
// stream may belong to the newer container, which has a tail of its own.
func reconnectTail(ctx context.Context, tail *Tail, resumeRequest *ResumeRequest, filter *targetFilter, target *Target) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		poll := time.NewTicker(targetPollInterval)
		defer poll.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-poll.C:
				if !filter.isCurrent(target) {
					cancel()
					return
				}
			}
		}
	}()
	if resumeRequest == nil {
		return tail.Start(ctx)
	}
	return tail.Resume(ctx, resumeRequest)
}

func chooseSelector(ctx context.Context, client kubernetes.Interface, namespace, kind, name string, selector labels.Selector) (labels.Selector, error) {
	if kind == "" {
		return selector, nil
	}
	if PodMatcher.Matches(kind) {
		// We use an exact match for pods instead of a label to select pods without labels.
		return labels.Everything(), nil
	}
	labelMap, err := retrieveLabelsFromResource(ctx, client, namespace, kind, name)
	if err != nil {
		return nil, err
	}
	if len(labelMap) == 0 {
		return nil, fmt.Errorf("resource %s/%s has no labels to select", kind, name)
	}
	return labels.SelectorFromSet(labelMap), nil
}

func retrieveLabelsFromResource(ctx context.Context, client kubernetes.Interface, namespace, kind, name string) (map[string]string, error) {
	opt := metav1.GetOptions{}
	switch {
	// core
	case ReplicationControllerMatcher.Matches(kind):
		o, err := client.CoreV1().ReplicationControllers(namespace).Get(ctx, name, opt)
		if err != nil {
			return nil, err
		}
		if o.Spec.Template == nil { // RC's spec.template is a pointer field
			return nil, fmt.Errorf("%s does not have spec.template", name)
		}
		return o.Spec.Template.Labels, nil
	case ServiceMatcher.Matches(kind):
		o, err := client.CoreV1().Services(namespace).Get(ctx, name, opt)
		if err != nil {
			return nil, err
		}
		return o.Spec.Selector, nil
	// apps
	case DaemonSetMatcher.Matches(kind):
		o, err := client.AppsV1().DaemonSets(namespace).Get(ctx, name, opt)
		if err != nil {
			return nil, err
		}
		return o.Spec.Template.Labels, nil
	case DeploymentMatcher.Matches(kind):
		o, err := client.AppsV1().Deployments(namespace).Get(ctx, name, opt)
		if err != nil {
			return nil, err
		}
		return o.Spec.Template.Labels, nil
	case ReplicaSetMatcher.Matches(kind):
		o, err := client.AppsV1().ReplicaSets(namespace).Get(ctx, name, opt)
		if err != nil {
			return nil, err
		}
		return o.Spec.Template.Labels, nil
	case StatefulSetMatcher.Matches(kind):
		o, err := client.AppsV1().StatefulSets(namespace).Get(ctx, name, opt)
		if err != nil {
			return nil, err
		}
		return o.Spec.Template.Labels, nil
	// batch
	// We do not support cronjobs because they might not have labels to select.
	case JobMatcher.Matches(kind):
		o, err := client.BatchV1().Jobs(namespace).Get(ctx, name, opt)
		if err != nil {
			return nil, err
		}
		return o.Spec.Template.Labels, nil
	}
	return nil, fmt.Errorf("resource type %s is not supported", kind)
}
