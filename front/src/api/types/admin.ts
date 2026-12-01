import type { SpaceRole, User } from './auth';
import type { ID, ISODateTime, UserRef } from './common';
import type { Space } from './space';

export interface AdminSpace extends Space {
  /** Number of current members. */
  member_count: number;
  /** Number of knowledge bases in the space. */
  kb_count: number;
  /** The single owner, or null before activation. */
  owner: UserRef | null;
  /** Nonsecret invitation metadata shown while waiting for the first Owner. */
  pending_owner_invitation?: {
    /** Invitation UUID, distinct from the secret in the link. */
    id: ID;
    /** Invited mailbox. */
    email: string;
    /** Exclusive expiry time. */
    expires_at: ISODateTime;
  } | null;
}

export interface AdminUser extends User {
  spaces: Array<{ space_id: ID; space_name: string; role: SpaceRole }>;
}
