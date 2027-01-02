/**
 * Focus handling of ConfirmDialog (re #647): the initial focus, and the
 * return of the focus to the control that opened the dialog.
 */
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/svelte';
import ConfirmDialog from './ConfirmDialog.svelte';
import { confirm } from './confirm.svelte';

afterEach(() => {
  confirm.decide(false);
  document.getElementById('opener')?.remove();
});

function focusedOpener(): HTMLButtonElement {
  const opener = document.createElement('button');
  opener.id = 'opener';
  document.body.appendChild(opener);
  opener.focus();
  return opener;
}

describe('ConfirmDialog focus', () => {
  for (const [focusCancel, testid] of [
    [false, 'confirm-dialog-confirm'],
    [true, 'confirm-dialog-cancel'],
  ] as const) {
    it(`focuses ${testid} and returns the focus on close`, async () => {
      render(ConfirmDialog);
      const opener = focusedOpener();

      void confirm.ask({ message: 'do it?', kind: 'danger', focusCancel });
      await waitFor(() => expect(screen.getByTestId(testid)).toHaveFocus());

      screen.getByTestId('confirm-dialog-cancel').click();
      await waitFor(() => expect(opener).toHaveFocus());
    });
  }
});
