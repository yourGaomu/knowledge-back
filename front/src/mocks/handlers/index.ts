import { adminHandlers } from './admin';
import { authHandlers } from './auth';
import { batchHandlers } from './batches';
import { documentHandlers } from './documents';
import { governanceHandlers } from './governance';
import { graphHandlers } from './graph';
import { kbHandlers } from './kb';
import { searchHandlers } from './search';
import { spaceHandlers } from './spaces';

export const handlers = [
  ...authHandlers,
  ...spaceHandlers,
  ...kbHandlers,
  ...documentHandlers,
  ...batchHandlers,
  ...searchHandlers,
  ...graphHandlers,
  ...governanceHandlers,
  ...adminHandlers,
];
