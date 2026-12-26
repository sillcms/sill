import { useEffect, useState } from 'react';
import { proveSecondStep } from './account-security';
import { ProofDialog } from './proof-dialog';
import { finishSecondStepProof, listenForSecondStepProof } from './second-step-proof-requests';
import { showToast } from './toast';

export function ConfirmSecondStepDialog({ onSuccess, onClose }: { onSuccess?: () => void; onClose: () => void }) {
  return (
    <ProofDialog
      title="Confirm it's you"
      description="Enter your password to continue."
      submit={(proof) => proveSecondStep(proof)}
      onSuccess={() => {
        finishSecondStepProof(true);
        showToast("Confirmed. You can continue for 10 minutes.");
        onSuccess?.();
      }}
      onClose={() => {
        finishSecondStepProof(false);
        showToast('Nothing changed.');
        onClose();
      }}
    />
  );
}

export function SecondStepProofGate() {
  const [challenge, setChallenge] = useState(0);
  useEffect(() => listenForSecondStepProof(() => setChallenge((count) => count + 1)), []);
  if (!challenge) return null;
  return <ConfirmSecondStepDialog onSuccess={() => setChallenge(0)} onClose={() => setChallenge(0)} />;
}
