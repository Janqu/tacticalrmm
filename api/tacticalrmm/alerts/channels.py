import uuid

from django.shortcuts import get_object_or_404
from rest_framework import serializers
from rest_framework.permissions import IsAuthenticated
from rest_framework.response import Response
from rest_framework.views import APIView

from core.models import GlobalKVStore
from core.permissions import CoreSettingsPerms
from tacticalrmm.permissions import _has_perm
from .matrix import channel_token
from .matrix_transport import MatrixError, send_message, validate_destination
from .models import MatrixChannel, MatrixDelivery


class ChannelSerializer(serializers.ModelSerializer):
    severities = serializers.ListField(child=serializers.ChoiceField(choices=["error", "warning", "info"]), allow_empty=False)

    class Meta:
        model = MatrixChannel
        fields = ["id", "name", "homeserver", "room_id", "token_key", "enabled", "severities", "send_resolved"]

    def validate(self, attrs):
        def value(key):
            return attrs.get(key, getattr(self.instance, key, ""))
        try:
            validate_destination(value("homeserver"), value("room_id"))
        except ValueError as exc:
            raise serializers.ValidationError(str(exc))
        key = value("token_key")
        if not key or len(key) > 25 or any(c.isspace() for c in key) or "{" in key:
            raise serializers.ValidationError({"token_key": "Name eines globalen Schlüssels, ohne Platzhalter."})
        entries = list(GlobalKVStore.objects.filter(name=key).values_list("value", flat=True)[:2])
        if len(entries) != 1 or not entries[0].strip():
            raise serializers.ValidationError({"token_key": "Kein eindeutiger, gefüllter globaler Schlüssel mit diesem Namen vorhanden. Den vollständigen Bot-Token im globalen Schlüsselspeicher als Wert hinterlegen und hier nur dessen Namen eintragen."})
        return attrs


class MatrixChannelWritePermission(CoreSettingsPerms):
    def has_permission(self, request, view):
        # Changing the destination or testing it can disclose the selected secret.
        return super().has_permission(request, view) and (
            request.method in ("GET", "HEAD", "OPTIONS")
            or _has_perm(request, "can_view_global_keystore")
        )


class MatrixChannels(APIView):
    permission_classes = [IsAuthenticated, MatrixChannelWritePermission]

    def get(self, request):
        return Response(ChannelSerializer(MatrixChannel.objects.order_by("name"), many=True).data)

    def post(self, request):
        serializer = ChannelSerializer(data=request.data)
        serializer.is_valid(raise_exception=True)
        serializer.save()
        return Response(serializer.data, status=201)


class MatrixChannelDetail(APIView):
    permission_classes = [IsAuthenticated, MatrixChannelWritePermission]

    def put(self, request, pk):
        serializer = ChannelSerializer(get_object_or_404(MatrixChannel, pk=pk), data=request.data)
        serializer.is_valid(raise_exception=True)
        serializer.save()
        return Response(serializer.data)


class MatrixChannelTest(APIView):
    permission_classes = [IsAuthenticated, MatrixChannelWritePermission]

    def post(self, request, pk):
        channel = get_object_or_404(MatrixChannel, pk=pk)
        try:
            send_message(channel.homeserver, channel.room_id, channel_token(channel),
                         "Tactical RMM · Testnachricht für den Matrix-Alarmkanal", uuid.uuid4())
        except (MatrixError, ValueError) as exc:
            return Response({"detail": str(exc)}, status=400)
        return Response({"detail": "Testnachricht gesendet."})


class MatrixChannelOptions(APIView):
    permission_classes = [IsAuthenticated]

    def get(self, request):
        from rest_framework.exceptions import PermissionDenied
        if not any(_has_perm(request, perm) for perm in (
                "can_list_alerttemplates", "can_manage_alerttemplates", "can_manage_sites", "can_view_core_settings", "can_edit_agent")):
            raise PermissionDenied()
        return Response(list(MatrixChannel.objects.order_by("name").values("id", "name", "enabled")))


class MatrixChannelHistory(APIView):
    permission_classes = [IsAuthenticated, CoreSettingsPerms]

    def get(self, request, pk):
        get_object_or_404(MatrixChannel, pk=pk)
        return Response(list(MatrixDelivery.objects.filter(channel_id=pk).order_by("-id").values(
            "id", "alert_id", "event", "sent_at", "last_error")[:30]))
