package keyedlocks

//: тесты Locks — стабильность указателя по ключу,
// изоляция разных ключей, гонка под -race.

import (
	"sync"
	"testing"
)

func TestKeyedLocksSameKeySameMutex(t *testing.T) {
	var l Locks
	a, b := l.Mutex("sess"), l.Mutex("sess")
	if a != b {
		t.Fatal("same key must yield same mutex instance")
	}
	if l.Mutex("other") == a {
		t.Fatal("different keys must not share a mutex")
	}
}

func TestKeyedLocksConcurrentSerialization(t *testing.T) {
	var l Locks
	const goroutines = 16
	const iters = 50
	counter := 0
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			mu := l.Mutex("hot")
			for j := 0; j < iters; j++ {
				mu.Lock()
				counter++ // защищено пер-ключевым мьютексом
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if counter != goroutines*iters {
		t.Fatalf("lost updates: counter=%d, want %d", counter, goroutines*iters)
	}
}
