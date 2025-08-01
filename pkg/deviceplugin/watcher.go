package deviceplugin

import (
	"github.com/fsnotify/fsnotify"
)

// FileWatcher watches for file system events using fsnotify
type FileWatcher struct {
	Events  chan fsnotify.Event
	Errors  chan error
	watcher *fsnotify.Watcher
}

// NewFileWatcher creates a new file watcher for the given directory
func NewFileWatcher(dir string) (*FileWatcher, error) {
	fsWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	w := &FileWatcher{
		Events:  make(chan fsnotify.Event),
		Errors:  make(chan error),
		watcher: fsWatcher,
	}

	if err := fsWatcher.Add(dir); err != nil {
		fsWatcher.Close()
		return nil, err
	}

	go w.run()
	return w, nil
}

// Close stops the file watcher
func (w *FileWatcher) Close() error {
	return w.watcher.Close()
}

// run forwards events from fsnotify to our channels
func (w *FileWatcher) run() {
	defer close(w.Events)
	defer close(w.Errors)

	for {
		select {
		case event, ok := <-w.watcher.Events:
			if !ok {
				return
			}
			w.Events <- event
		case err, ok := <-w.watcher.Errors:
			if !ok {
				return
			}
			w.Errors <- err
		}
	}
}
