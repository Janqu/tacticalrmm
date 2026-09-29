"""Encrypted attachment bytes stay in PostgreSQL; the Fernet key stays outside it."""
import logging

from io import BytesIO
from pathlib import Path

from cryptography.fernet import Fernet, InvalidToken
from django.conf import settings
from django.core.files.uploadhandler import FileUploadHandler
from django.core.files.uploadedfile import InMemoryUploadedFile
from django.db import transaction
from django.http import FileResponse
from django.shortcuts import get_object_or_404
from rest_framework.exceptions import APIException, ValidationError
from rest_framework.parsers import MultiPartParser
from rest_framework.response import Response
from rest_framework.views import APIView

from .models import Asset, AssetAttachment, AssetEvent
from .views import InventoryPermission, assets_for

logger = logging.getLogger(__name__)

MAX_SIZE = 10 * 1024 * 1024
EXTENSIONS = {".pdf", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".txt", ".csv", ".doc", ".docx", ".xls", ".xlsx", ".ppt", ".pptx", ".odt", ".ods", ".odp"}


class EncryptionUnavailable(APIException):
    status_code = 503
    default_detail = "Der verschlüsselte Dokumentenspeicher ist derzeit nicht verfügbar."


def cipher():
    try:
        key_file = getattr(settings, "QDT_INVENTORY_ATTACHMENT_KEY_FILE", "/etc/tacticalrmm/inventory-attachments.key")
        return Fernet(Path(key_file).read_bytes().strip())
    except OSError as error:
        logger.error("Inventory attachment key cannot be read (%s). Check configured path and service permissions.", type(error).__name__)
        raise EncryptionUnavailable() from error
    except ValueError as error:
        logger.error("Inventory attachment key has an invalid Fernet format.")
        raise EncryptionUnavailable() from error


def decrypt(value):
    try:
        return cipher().decrypt(bytes(value))
    except InvalidToken as error:
        logger.error("Inventory attachment cannot be decrypted: key mismatch or damaged ciphertext.")
        raise EncryptionUnavailable() from error


class EncryptedUploadHandler(FileUploadHandler):
    """Never spill unencrypted uploads to Django's temporary-file handler."""
    def __init__(self, request):
        super().__init__(request)
        self.total = 0

    def new_file(self, *args, **kwargs):
        super().new_file(*args, **kwargs)
        self.buffer = BytesIO()

    def receive_data_chunk(self, raw_data, start):
        self.total += len(raw_data)
        if self.total > MAX_SIZE:
            raise ValidationError("Maximal 10 MiB pro Upload sind erlaubt.")
        self.buffer.write(raw_data)

    def file_complete(self, file_size):
        self.buffer.seek(0)
        return InMemoryUploadedFile(self.buffer, self.field_name, self.file_name, self.content_type, file_size, self.charset)


def metadata(attachment):
    return {"id": attachment.pk, "name": decrypt(attachment.encrypted_name).decode("utf-8"),
            "size": attachment.size, "uploaded_at": attachment.uploaded_at.isoformat()}


class AttachmentList(APIView):
    permission_classes = [InventoryPermission]
    parser_classes = [MultiPartParser]

    def initialize_request(self, request, *args, **kwargs):
        request.upload_handlers = [EncryptedUploadHandler(request)]
        return super().initialize_request(request, *args, **kwargs)

    def get(self, request, pk):
        asset = get_object_or_404(assets_for(request.user), pk=pk)
        response = Response([metadata(a) for a in asset.attachments.defer("encrypted_content")])
        response["Cache-Control"] = "no-store"
        return response

    def post(self, request, pk):
        asset = get_object_or_404(assets_for(request.user), pk=pk)
        encryption = cipher()  # Fail closed before reading the file.
        files = request.FILES.getlist("file")
        if len(files) != 1 or len(request.FILES) != 1:
            raise ValidationError("Bitte genau eine Datei auswählen.")
        upload = files[0]
        name = upload.name.replace("\\", "/").rsplit("/", 1)[-1]
        if not name or len(name) > 255 or any(ord(c) < 32 or ord(c) == 127 for c in name):
            raise ValidationError("Ungültiger Dateiname.")
        if Path(name).suffix.lower() not in EXTENSIONS:
            raise ValidationError("Erlaubt sind PDF, Office-Dokumente, Text/CSV sowie PNG, JPEG, WebP und GIF.")
        if not 0 < upload.size <= MAX_SIZE:
            raise ValidationError("Dateien müssen zwischen 1 Byte und 10 MiB groß sein.")
        encrypted = encryption.encrypt(upload.read())
        with transaction.atomic():
            Asset.objects.select_for_update().get(pk=asset.pk)
            if asset.attachments.count() >= 50:
                raise ValidationError("Maximal 50 Anhänge pro Gerät sind erlaubt.")
            attachment = AssetAttachment.objects.create(asset=asset, encrypted_name=encryption.encrypt(name.encode("utf-8")), encrypted_content=encrypted, size=upload.size, uploaded_by=request.user)
            AssetEvent.objects.create(asset=asset, actor=request.user, actor_name=request.user.username,
                                      changes={"attachment": {"before": None, "after": f"Anhang #{attachment.pk} hinzugefügt"}})
        return Response(metadata(attachment), status=201)


class AttachmentDetail(APIView):
    permission_classes = [InventoryPermission]

    def get(self, request, pk, attachment_id):
        asset = get_object_or_404(assets_for(request.user), pk=pk)
        attachment = get_object_or_404(AssetAttachment, asset=asset, pk=attachment_id)
        response = FileResponse(BytesIO(decrypt(attachment.encrypted_content)), as_attachment=True,
                                filename=decrypt(attachment.encrypted_name).decode("utf-8"), content_type="application/octet-stream")
        response["Cache-Control"] = "no-store"
        response["X-Content-Type-Options"] = "nosniff"
        return response

    def delete(self, request, pk, attachment_id):
        asset = get_object_or_404(assets_for(request.user), pk=pk)
        with transaction.atomic():
            attachment = get_object_or_404(AssetAttachment.objects.select_for_update(), asset=asset, pk=attachment_id)
            AssetEvent.objects.create(asset=asset, actor=request.user, actor_name=request.user.username,
                                      changes={"attachment": {"before": f"Anhang #{attachment.pk}", "after": "Entfernt"}})
            attachment.delete()
        return Response(status=204)
