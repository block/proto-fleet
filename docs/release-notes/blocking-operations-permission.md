# Blocking operations permission: upgrade notes

Users with organization-wide `devicewrite:recover` permission can inspect and
clear blocking operations. Built-in owners receive this permission automatically.
Custom roles require an explicit grant under **Administration** in the role editor.

Pending team invitations sent by built-in owners become invalid after this
upgrade. Owners must reissue them. The new permission increments the owner's
role revision, which invalidates the saved invitation authority. Granting the
permission to a custom role also invalidates pending team invitations that depend
on that role.

Restored browser sessions refresh permissions before protected pages render.
