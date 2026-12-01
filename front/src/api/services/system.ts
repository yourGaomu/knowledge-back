import { http } from '../http';
import { API_PREFIX } from '../paths';
import type { Capabilities } from '../types';

export const systemApi = {
  capabilities: () => http.get<Capabilities>(`${API_PREFIX}/system/capabilities`),
};
