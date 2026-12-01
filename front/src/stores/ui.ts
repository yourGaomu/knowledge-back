import { create } from 'zustand';
import { persist } from 'zustand/middleware';

interface UiState {
  siderCollapsed: boolean;
  tableDensity: 'middle' | 'small';
  searchDiagOpen: boolean;
  setSiderCollapsed: (collapsed: boolean) => void;
  toggleSider: () => void;
  setTableDensity: (density: 'middle' | 'small') => void;
  setSearchDiagOpen: (open: boolean) => void;
}

export const useUiStore = create<UiState>()(
  persist(
    (set) => ({
      siderCollapsed: false,
      tableDensity: 'middle',
      searchDiagOpen: true,
      setSiderCollapsed: (siderCollapsed) => set({ siderCollapsed }),
      toggleSider: () => set((s) => ({ siderCollapsed: !s.siderCollapsed })),
      setTableDensity: (tableDensity) => set({ tableDensity }),
      setSearchDiagOpen: (searchDiagOpen) => set({ searchDiagOpen }),
    }),
    { name: 'mk.ui' },
  ),
);
