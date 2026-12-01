import { http } from '../http';
import { seg, spaceBase } from '../paths';
import type {
  CursorParams,
  Invitation,
  InvitationCreateResult,
  Member,
  Page,
  SpaceRole,
} from '../types';

export interface MemberListParams extends CursorParams {
  q?: string;
  role?: SpaceRole;
}

export const membersApi = {
  list: (spaceId: string, params?: MemberListParams) =>
    http.get<Page<Member>>(`${spaceBase(spaceId)}/members`, {
      query: params ? { ...params } : undefined,
    }),

  updateRole: (spaceId: string, userId: string, role: SpaceRole) =>
    http.patch<Member>(`${spaceBase(spaceId)}/members/${seg(userId)}`, {
      body: { role },
    }),

  remove: (spaceId: string, userId: string) =>
    http.del<void>(`${spaceBase(spaceId)}/members/${seg(userId)}`),

  /** Transfers the space to targetUserId and returns the promoted and previous Owner memberships. */
  transferOwnership: (spaceId: string, targetUserId: string) =>
    http.post<{ owner: Member; previous_owner: Member }>(
      `${spaceBase(spaceId)}/ownership-transfer`,
      { body: { target_user_id: targetUserId } },
    ),

  listInvitations: (spaceId: string, status?: Invitation['status']) =>
    http.get<Invitation[]>(`${spaceBase(spaceId)}/invitations`, {
      query: { status },
    }),

  createInvitations: (
    spaceId: string,
    body: { emails: string[]; role: SpaceRole },
  ) =>
    http.post<{ results: InvitationCreateResult[] }>(
      `${spaceBase(spaceId)}/invitations`,
      { body },
    ),

  resendInvitation: (spaceId: string, invitationId: string) =>
    http.post<InvitationCreateResult>(
      `${spaceBase(spaceId)}/invitations/${seg(invitationId)}/resend`,
    ),

  revokeInvitation: (spaceId: string, invitationId: string) =>
    http.del<void>(`${spaceBase(spaceId)}/invitations/${seg(invitationId)}`),
};
