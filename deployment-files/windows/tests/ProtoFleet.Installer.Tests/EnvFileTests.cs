using FluentAssertions;
using ProtoFleet.Installer.Core;
using Xunit;

namespace ProtoFleet.Installer.Tests;

public sealed class EnvFileTests
{
    [Fact]
    public void BuildGenerated_ShouldIncludeRequiredKeysAndValidSecrets()
    {
        var values = EnvFile.BuildGenerated();

        EnvFile.HasRequiredKeys(values, out var missing).Should().BeTrue();
        missing.Should().BeEmpty();

        EnvFile.ValidateSecrets(values, out var error).Should().BeTrue();
        error.Should().BeNull();
    }

    [Fact]
    public void BuildGenerated_ShouldNotIncludeRetiredAuthSecret()
    {
        var values = EnvFile.BuildGenerated();

        values.Should().NotContainKey("AUTH_CLIENT_SECRET_KEY");
    }

    [Fact]
    public void ValidateSecrets_ShouldAcceptRetiredAuthSecretFromOlderInstaller()
    {
        var values = EnvFile.BuildGenerated();
        values["AUTH_CLIENT_SECRET_KEY"] = "short";

        EnvFile.HasRequiredKeys(values, out var missing).Should().BeTrue();
        missing.Should().BeEmpty();

        EnvFile.ValidateSecrets(values, out var error).Should().BeTrue();
        error.Should().BeNull();
    }

    [Fact]
    public void ValidateSecrets_ShouldFailForInvalidEncryptionKey()
    {
        var values = EnvFile.BuildGenerated();
        values["ENCRYPT_SERVICE_MASTER_KEY"] = "not-base64";

        EnvFile.ValidateSecrets(values, out var error).Should().BeFalse();
        error.Should().Contain("ENCRYPT_SERVICE_MASTER_KEY");
    }
}
