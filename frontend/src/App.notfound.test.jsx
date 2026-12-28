import React from 'react';
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { MemoryRouter, Routes, Route } from 'react-router-dom';
import { describe, expect, it, vi } from 'vitest';

// Route-level tests for stargate-c1gx: unknown paths must render a real 404
// view instead of silently falling back to the home block view, while /docs
// and the home route keep rendering as before.

vi.mock('./context/AuthContext', () => ({
  AuthProvider: ({ children }) => children,
  useAuth: () => ({ auth: { apiKey: '', wallet: '', email: '' }, signOut: () => {} }),
}));

vi.mock('./context/ThemeContext', () => ({
  ThemeProvider: ({ children }) => children,
  useTheme: () => ({ isDarkMode: false, useSystemTheme: false, setTheme: () => {} }),
}));

// Hoisted so the useBlocks mock factory (invoked while ./App is imported)
// can reference the shared fixtures without a TDZ error.
const { pendingTip, historyBlock } = vi.hoisted(() => ({
  pendingTip: {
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
  },
  historyBlock: {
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
  },
}));

vi.mock('./hooks/useBlocks', () => ({
  useBlocks: () => ({
    blocks: [pendingTip, historyBlock],
    selectedBlock: pendingTip,
    isUserNavigating: false,
    isInitializing: false,
    hasNewer: false,
    handleBlockSelect: () => {},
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

// Stub the hero's Open Contracts lead-in so the home test focuses on routing
// instead of the contracts fetch.
vi.mock('./components/Block/OpenContractsView', () => ({
  default: () => <div data-testid="open-contracts-view" />,
}));

import App from './App';
import NotFoundPage from './pages/NotFoundPage';

describe('unknown routes (stargate-c1gx)', () => {
  it('renders the 404 view instead of the home block view', async () => {
    render(
      <MemoryRouter initialEntries={['/documents']}>
        <App />
      </MemoryRouter>
    );

    expect(await screen.findByText('404')).toBeInTheDocument();
    expect(screen.getByText('/documents')).toBeInTheDocument();
    // The home view must not sneak in behind the 404.
    expect(screen.queryByTestId('open-contracts-view')).not.toBeInTheDocument();
  });

  it('still renders the home block view at /', async () => {
    render(
      <MemoryRouter initialEntries={['/']}>
        <App />
      </MemoryRouter>
    );

    expect(await screen.findByTestId('open-contracts-view')).toBeInTheDocument();
    expect(screen.queryByText('404')).not.toBeInTheDocument();
  });

  it('still renders the documentation page at /docs', async () => {
    render(
      <MemoryRouter initialEntries={['/docs']}>
        <App />
      </MemoryRouter>
    );

    expect(await screen.findByRole('heading', { name: 'Documentation' })).toBeInTheDocument();
    expect(screen.queryByText('404')).not.toBeInTheDocument();
  });
});

describe('NotFoundPage', () => {
  it('shows the unknown path and navigates home from the CTA', async () => {
    render(
      <MemoryRouter initialEntries={['/documents']}>
        <Routes>
          <Route path="/" element={<div data-testid="home-view">home</div>} />
          <Route path="*" element={<NotFoundPage />} />
        </Routes>
      </MemoryRouter>
    );

    expect(screen.getByText('404')).toBeInTheDocument();
    expect(screen.getByText('/documents')).toBeInTheDocument();

    // user-event v13 (installed) has no setup(); click acts directly.
    await userEvent.click(screen.getByRole('button', { name: 'Back to Blocks' }));
    expect(screen.getByTestId('home-view')).toBeInTheDocument();
  });
});