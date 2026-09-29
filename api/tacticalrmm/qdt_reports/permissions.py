from django.db.models import Q
from rest_framework.permissions import BasePermission

from clients.models import Site
from tacticalrmm.permissions import _has_perm


class ReportPermission(BasePermission):
    def has_permission(self, request, view):
        if not request.user.is_authenticated or request.user.is_installer_user:
            return False
        if request.method in ("GET", "HEAD", "OPTIONS"):
            return _has_perm(request, "can_view_reports") or _has_perm(
                request, "can_manage_reports"
            )
        return _has_perm(request, "can_manage_reports")


def visible_sites(user):
    sites = Site.objects.all()
    role = user.get_and_set_role_cache()
    if user.is_superuser or (role and role.is_superuser):
        return sites
    if not role or user.is_installer_user:
        return sites.none()
    clients = list(role.can_view_clients.values_list("pk", flat=True))
    allowed_sites = list(role.can_view_sites.values_list("pk", flat=True))
    if clients or allowed_sites:
        sites = sites.filter(Q(client_id__in=clients) | Q(pk__in=allowed_sites))
    return sites
