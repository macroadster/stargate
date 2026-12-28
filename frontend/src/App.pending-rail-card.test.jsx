import React from 'react';
import { render, screen, fireEvent } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

// Composition test for the stargate-4sml revert: the pending tip must be
// reachable as a future block in the history rail, not as a link inside the
// current block. On a confirmed-block page the rail carries the "Pending
// Block" card — the way back to Open Contracts — and clicking it selects the
// tip and navigates to /pending. On /pending the rail leaves the tip out so
// the hero remains its single presentation (stargate-620j dedup).

// The rail card lives in the default signed-in view (hideCleanBlocks=false).
// With apiKey='' the app flips to contracts-only mode, where
// blockHasSmartContract skips the isFuture tip and the card never renders —
// so sign in for this test.
vi.mock('./context/AuthContext', () => ({
  AuthProvider: ({ children }) => children,
  useAuth: () => ({ auth: { apiKey: 'test-key', wallet: '', email: '' }, signOut: () => {} }),
}));

vi.mock('./context/ThemeContext', () => ({
  ThemeProvider: ({ children }) => children,
  useTheme: () => ({ isDarkMode: false, useSystemTheme: false, setTheme: () => {} }),
}));

// Hoisted so the react-router-dom / useBlocks mock factories (invoked while
// ./App is imported) can reference the shared spies + fixtures without a
// TDZ error. Per-test state (heightParam / pathname / selectedBlock) is
// mutated before each render; the factories read it at render time.
const { mocks } = vi.hoisted(() => {
  const pendingTip = {
    height: 168881,
    timestamp: Math.floor(Date.now() / 1000) + 600,
    hash: 'pending...',
    isFuture: true,
    tx_count: 0,
    smart_contract_count: 0,
    inscription_count: 0,
    has_images: false,
    smart_contracts: [],
    witness_images: [],
  };
  const historyBlock = {
    height: 168880,
    timestamp: Math.floor(Date.now() / 1000) - 600,
    hash: 'block-168880',
    tx_count: 12,
    smart_contract_count: 1,
    has_smart_contract: true,
    inscription_count: 0,
    has_images: true,
    smart_contracts: [],
    witness_images: [],
  };
  return {
    mocks: {
      pendingTip,
      historyBlock,
      navigateSpy: vi.fn(),
      handleBlockSelectSpy: vi.fn(),
      heightParam: '168880',
      pathname: '/block/168880',
      selectedBlock: historyBlock,
    },
  };
});

vi.mock('react-router-dom', () => ({
  Routes: ({ children }) => <div>{children}</div>,
  Route: ({ element }) => element || null,
  useParams: () => ({ height: mocks.heightParam }),
  useNavigate: () => mocks.navigateSpy,
  useLocation: () => ({ pathname: mocks.pathname }),
}));

vi.mock('./hooks/useBlocks', () => ({
  useBlocks: () => ({
    blocks: [mocks.pendingTip, mocks.historyBlock],
    selectedBlock: mocks.selectedBlock,
    isUserNavigating: false,
    isInitializing: false,
    hasNewer: false,
    handleBlockSelect: mocks.handleBlockSelectSpy,
    setSelectedBlock: () => {},
    setIsUserNavigating: () => {},
    setManualHeight: () => {},
    loadMoreBlocks: () => {},
    loadNewerBlocks: () => {},
    refreshBlocks: () => {},
    hasMore: false,
    nextCursor: null,
  }),
}));

vi.mock('./hooks/useInscriptions', () => ({
  useInscriptions: () => ({
    inscriptions: [],
    hasMoreImages: false,
    loadMoreInscriptions: () => {},
    isLoading: false,
    error: null,
  }),
}));

// Stub the Open Contracts list so the test focuses on the rail card
// instead of the contracts fetch.
vi.mock('./components/Block/OpenContractsView', () => ({
  default: () => <div data-testid="open-contracts-view" />,
}));

import { MainContent } from './App';

describe('pending-tip rail card (stargate-4sml revert)', () => {
  beforeEach(() => {
    mocks.navigateSpy.mockClear();
    mocks.handleBlockSelectSpy.mockClear();
    // The rail card is the default signed-in view; make sure the
    // contracts-only preference is not set from an earlier test.
    sessionStorage.clear();
    // jsdom does not implement scrollIntoView; the URL-navigation effect
    // calls it on the selected card.
    if (!Element.prototype.scrollIntoView) {
      Element.prototype.scrollIntoView = () => {};
    }
  });

  it('renders the pending tip as a future block in the history rail', () => {
    mocks.heightParam = '168880';
    mocks.pathname = '/block/168880';
    mocks.selectedBlock = mocks.historyBlock;
    render(<MainContent />);

    // The confirmed block shows its contracts (not the pending view)…
    expect(screen.queryByTestId('open-contracts-view')).not.toBeInTheDocument();
    // …and the rail carries the pending tip as the way back to Open
    // Contracts (the hero link is gone).
    expect(screen.getByText('Pending Block')).toBeInTheDocument();
    expect(screen.getByText('Block 168881')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /open contracts/i })).not.toBeInTheDocument();
  });

  it('selects the pending tip and navigates to /pending when the card is clicked', () => {
    mocks.heightParam = '168880';
    mocks.pathname = '/block/168880';
    mocks.selectedBlock = mocks.historyBlock;
    render(<MainContent />);

    fireEvent.click(screen.getByText('Block 168881'));

    // Selection-first: the pending tip is selected through the normal click
    // path, then the route follows to /pending (route-sync keeps it there).
    expect(mocks.handleBlockSelectSpy).toHaveBeenCalledWith(
      expect.objectContaining({ height: 168881, isFuture: true })
    );
    expect(mocks.navigateSpy).toHaveBeenCalledWith('/pending');
  });

  it('leaves the pending tip out of the rail on the pending view', () => {
    mocks.heightParam = undefined;
    mocks.pathname = '/pending';
    mocks.selectedBlock = mocks.pendingTip;
    render(<MainContent />);

    // The hero is the pending tip's single presentation and still leads
    // into Open Contracts.
    expect(screen.getByText('Block 168881')).toBeInTheDocument();
    expect(screen.getByTestId('open-contracts-view')).toBeInTheDocument();
    // The rail carries real blocks only — no pending card (stargate-620j).
    expect(screen.queryByText('Pending Block')).not.toBeInTheDocument();
  });
});