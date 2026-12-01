import type { SpaceRole } from './auth';
import type { ErrorCode, ID, ISODateTime, UserRef } from './common';

export interface Member {
  /** 成员账号引用；邮箱仅在该空间的成员列表中可见。 */
  user: UserRef & { email: string };
  /** 成员在当前空间的角色。 */
  role: SpaceRole;
  /** 建立当前成员关系的时间。 */
  joined_at: ISODateTime;
  /** 最近活动时间；未采集时省略或为 null。 */
  last_active_at?: ISODateTime | null;
}

export interface Invitation {
  /** 管理用邀请 ID，不是核销令牌。 */
  id: ID;
  /** 绑定的受邀邮箱。 */
  email: string;
  /** 核销后授予的空间角色。 */
  role: SpaceRole;
  /** 当前生命周期状态。 */
  status: 'pending' | 'accepted' | 'revoked' | 'expired';
  /** 发出邀请的操作者引用。 */
  invited_by: UserRef;
  /** 邀请签发时间。 */
  created_at: ISODateTime;
  /** 邀请有效期的截止时间。 */
  expires_at: ISODateTime;
}

export interface InvitationCreateResult {
  /** 对应本条结果的邮箱。 */
  email: string;
  /** 服务端是否成功签发。 */
  ok: boolean;
  /** 成功时返回的非秘密邀请信息。 */
  invitation?: Invitation;
  /** 仅签发成功时返回、供人工交付的一次性链接。 */
  invite_url?: string;
  /** 单邮箱未签发时的公开错误码与文案。 */
  error?: { code: ErrorCode; message: string };
}
