type SecondStepProofListener = () => void;

let listener: SecondStepProofListener | null = null;
let waiters: ((proved: boolean) => void)[] = [];
let proofFinishedAt = 0;

export function listenForSecondStepProof(next: SecondStepProofListener): () => void {
  listener = next;
  return () => {
    if (listener !== next) return;
    listener = null;
    // Nobody can answer them any more, and a waiter that stays would keep the
    // next page from opening its dialog.
    finishSecondStepProof(false);
  };
}

export function secondStepProofHasListener(): boolean {
  return listener !== null;
}

// Every request that failed before the proof joins the one open dialog.
export function waitForSecondStepProof(startedAt: number): Promise<boolean> {
  // A response can belong to a request that started before the proof and read
  // the session first; it may join the proof that has just finished.
  if (startedAt < proofFinishedAt) return Promise.resolve(true);
  if (!listener) return Promise.resolve(false);
  return new Promise((resolve) => {
    const first = waiters.length === 0;
    waiters.push(resolve);
    if (first) listener?.();
  });
}

export function finishSecondStepProof(proved: boolean) {
  if (proved) proofFinishedAt = Date.now();
  const pending = waiters;
  waiters = [];
  for (const resolve of pending) resolve(proved);
}
